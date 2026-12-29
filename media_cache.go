package main

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

const (
	mediaCacheMinBytes = 64 << 10   // 64 KiB sanity threshold against error pages
	mediaCacheMaxBytes = 150 << 20  // 150 MiB upper bound per cached asset
)

var assetPlaceholderRe = regexp.MustCompile(`\{\{asset:(https://[^\}\s"']+)\}\}`)

// mediaCache provides two generic host capabilities on one ephemeral loopback
// HTTP server (127.0.0.1:0):
//  1. Caching https:// media assets (e.g. MP4) under dataDir/cache/ and serving
//     them with full HTTP byte-range support for native WKWebView/AVPlayer.
//  2. Hosting ephemeral scene-supplied stage HTML documents at /stage/<token>,
//     isolated from the mygo:// origin so full-screen stages have zero access
//     to window.mygo or privileged host APIs.
type mediaCache struct {
	cacheDir string
	minBytes int64
	client   *http.Client

	mu          sync.Mutex
	downloading map[string]bool
	stages      map[string]string
	closed      bool
	baseURL     string
	ln          net.Listener
	srv         *http.Server
}

func newMediaCache(cacheDir string) *mediaCache {
	return &mediaCache{
		cacheDir:    cacheDir,
		minBytes:    mediaCacheMinBytes,
		downloading: make(map[string]bool),
		stages:      make(map[string]string),
		client: &http.Client{
			Timeout: 10 * time.Minute,
			Transport: &http.Transport{
				DialContext:         (&net.Dialer{Timeout: 15 * time.Second}).DialContext,
				TLSHandshakeTimeout: 15 * time.Second,
			},
		},
	}
}

func validateAssetURL(rawURL string) (string, string, error) {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return "", "", fmt.Errorf("invalid asset url: %w", err)
	}
	if u.Scheme != "https" || u.Host == "" {
		return "", "", errors.New("asset url must use https")
	}
	host := strings.ToLower(u.Hostname())
	if host == "localhost" || host == "127.0.0.1" || host == "::1" {
		return "", "", errors.New("asset url host not allowed")
	}
	if ip := net.ParseIP(host); ip != nil && (ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast()) {
		return "", "", errors.New("private asset ip not allowed")
	}
	ext := strings.ToLower(filepath.Ext(u.Path))
	switch ext {
	case ".mp4", ".webm", ".mov", ".m4v", ".mp3", ".m4a", ".ogg", ".wav", ".png", ".jpg", ".jpeg", ".webp":
	default:
		ext = ".bin"
	}
	sum := sha256.Sum256([]byte(u.String()))
	return hex.EncodeToString(sum[:]) + ext, u.String(), nil
}

func (m *mediaCache) filePath(key string) string {
	return filepath.Join(m.cacheDir, key)
}

func (m *mediaCache) hasCached(key string) bool {
	info, err := os.Stat(m.filePath(key))
	return err == nil && !info.IsDir() && info.Size() >= m.minBytes
}

// CacheAsset prefetches rawURL into local cache if missing and returns the
// local loopback URL when cached, or rawURL immediately while downloading.
func (m *mediaCache) CacheAsset(rawURL string) (string, error) {
	key, cleanURL, err := validateAssetURL(rawURL)
	if err != nil {
		return "", err
	}
	if m.hasCached(key) {
		if base, err := m.ensureServer(); err == nil && base != "" {
			return base + "/assets/" + key, nil
		}
		return cleanURL, nil
	}
	m.prefetch(key, cleanURL)
	return cleanURL, nil
}

// ResolvePlaceholders replaces {{asset:https://...}} tokens in stage HTML with
// local loopback URLs when cached, or their original https:// URLs otherwise.
func (m *mediaCache) ResolvePlaceholders(html string) string {
	if m == nil || !strings.Contains(html, "{{asset:") {
		return html
	}
	return assetPlaceholderRe.ReplaceAllStringFunc(html, func(match string) string {
		sub := assetPlaceholderRe.FindStringSubmatch(match)
		if len(sub) < 2 {
			return match
		}
		resolved, err := m.CacheAsset(sub[1])
		if err != nil || resolved == "" {
			return sub[1]
		}
		return resolved
	})
}

// RegisterStage publishes an ephemeral stage HTML document at /stage/<token>
// and returns its full loopback URL plus a cleanup function.
func (m *mediaCache) RegisterStage(html string) (stageURL string, release func(), err error) {
	base, err := m.ensureServer()
	if err != nil {
		return "", nil, err
	}
	var rnd [16]byte
	if _, err := rand.Read(rnd[:]); err != nil {
		return "", nil, err
	}
	token := hex.EncodeToString(rnd[:])
	resolved := m.ResolvePlaceholders(html)

	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return "", nil, errors.New("media cache closed")
	}
	m.stages[token] = resolved
	m.mu.Unlock()

	release = func() {
		m.mu.Lock()
		delete(m.stages, token)
		m.mu.Unlock()
	}
	return base + "/stage/" + token, release, nil
}

func (m *mediaCache) prefetch(key, rawURL string) {
	m.mu.Lock()
	if m.closed || m.downloading[key] {
		m.mu.Unlock()
		return
	}
	m.downloading[key] = true
	m.mu.Unlock()

	go func() {
		defer func() {
			m.mu.Lock()
			delete(m.downloading, key)
			m.mu.Unlock()
		}()
		backoffs := []time.Duration{20 * time.Second, 60 * time.Second, 5 * time.Minute}
		for attempt := 0; attempt <= len(backoffs); attempt++ {
			if m.isClosed() || m.hasCached(key) {
				return
			}
			if err := m.downloadOnce(key, rawURL); err == nil {
				return
			} else {
				log.Printf("nook: cache asset %s (attempt %d): %v", key, attempt+1, err)
			}
			if attempt < len(backoffs) {
				time.Sleep(backoffs[attempt])
			}
		}
	}()
}

func (m *mediaCache) isClosed() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.closed
}

func (m *mediaCache) downloadOnce(key, rawURL string) error {
	if err := os.MkdirAll(m.cacheDir, 0o755); err != nil {
		return err
	}
	req, err := http.NewRequest(http.MethodGet, rawURL, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "Nook/0.1")

	resp, err := m.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	if resp.ContentLength > mediaCacheMaxBytes {
		return fmt.Errorf("asset too large: %d bytes", resp.ContentLength)
	}

	dst := m.filePath(key)
	part := dst + ".part"
	f, err := os.OpenFile(part, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	written, copyErr := io.Copy(f, io.LimitReader(resp.Body, mediaCacheMaxBytes+1))
	closeErr := f.Close()
	if copyErr != nil {
		_ = os.Remove(part)
		return copyErr
	}
	if closeErr != nil {
		_ = os.Remove(part)
		return closeErr
	}
	if written > mediaCacheMaxBytes {
		_ = os.Remove(part)
		return errors.New("asset exceeded max size")
	}
	if resp.ContentLength > 0 && written != resp.ContentLength {
		_ = os.Remove(part)
		return fmt.Errorf("short download: %d of %d", written, resp.ContentLength)
	}
	if written < m.minBytes {
		_ = os.Remove(part)
		return fmt.Errorf("asset too small: %d bytes", written)
	}
	if err := os.Rename(part, dst); err != nil {
		_ = os.Remove(part)
		return err
	}
	return nil
}

func (m *mediaCache) ensureServer() (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return "", errors.New("media cache closed")
	}
	if m.baseURL != "" {
		return m.baseURL, nil
	}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", err
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/assets/", func(w http.ResponseWriter, r *http.Request) {
		key := strings.TrimPrefix(r.URL.Path, "/assets/")
		if key == "" || strings.Contains(key, "/") || strings.Contains(key, "..") {
			http.NotFound(w, r)
			return
		}
		path := m.filePath(key)
		if _, err := os.Stat(path); err != nil {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Cache-Control", "no-store")
		if strings.HasSuffix(key, ".mp4") {
			w.Header().Set("Content-Type", "video/mp4")
		}
		http.ServeFile(w, r, path)
	})
	mux.HandleFunc("/stage/", func(w http.ResponseWriter, r *http.Request) {
		token := strings.TrimPrefix(r.URL.Path, "/stage/")
		m.mu.Lock()
		doc, ok := m.stages[token]
		m.mu.Unlock()
		if !ok {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Security-Policy",
			"default-src 'none'; script-src 'unsafe-inline'; style-src 'unsafe-inline'; img-src data: https: http://127.0.0.1:*; media-src https: http://127.0.0.1:*; font-src data:; connect-src 'none'; frame-src 'none'; object-src 'none'; base-uri 'none'")
		_, _ = io.WriteString(w, doc)
	})
	srv := &http.Server{
		Handler:           mux,
		ReadHeaderTimeout: 10 * time.Second,
	}
	m.ln = ln
	m.srv = srv
	m.baseURL = "http://" + ln.Addr().String()

	go func() {
		if err := srv.Serve(ln); err != nil && err != http.ErrServerClosed {
			log.Printf("nook: media cache server: %v", err)
		}
	}()
	return m.baseURL, nil
}

func (m *mediaCache) Close() {
	if m == nil {
		return
	}
	m.mu.Lock()
	m.closed = true
	srv := m.srv
	ln := m.ln
	m.srv = nil
	m.ln = nil
	m.baseURL = ""
	m.stages = map[string]string{}
	m.mu.Unlock()

	if srv != nil {
		_ = srv.Close()
	} else if ln != nil {
		_ = ln.Close()
	}
}
