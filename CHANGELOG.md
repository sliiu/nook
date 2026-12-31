# Changelog

## 0.1.14

- Re-armed persisted one-shot stage schedules automatically on launch and poll when the local system clock is earlier than `fireAtMs` (while preserving one-shot anti-refire after `fireAtMs`).
- Fixed release-triggered GitHub Pages deployment by dispatching `pages.yml` on `main` from `release.yml`.

## 0.1.13

- Enabled audio autoplay (`AutoplayAllow`) for full-screen stage windows so scenes with synchronized audio and countdown chimes play cleanly without user interaction.

## 0.1.12

- Decoupled all scene-specific assets and schedules from the host binary; scenes now own their full-screen stage HTML, media URLs, and schedules through Nook's generic stage and cache primitives.

## 0.1.11

- Added generic full-screen stage primitives for scenes (`openStage`, `closeStage`, `stageStatus`): synchronized transparent click-through overlay windows across all displays with Esc to close.
- Added persistent one-shot stage scheduling (`scheduleStage`, `cancelStageSchedule`, no sleep catch-up) and generic HTTPS media caching (`cacheAsset`) with local loopback byte-range playback.
- Updated GitHub Actions release workflow to sign, notarize, and staple macOS `.dmg` and `.app` bundles with an Apple Developer ID certificate.

## 0.1.10

- A scene can read what is playing. The state comes through; macOS 26 does not name the track. The farm shows it above the radio.
- The farm shows the volume it read. Remembered plots no longer leave the badge at -1%.

## 0.1.9

- A catalog scene can read the volume. The farm keeps its control row and its look button when one of its reads fails.
- The farm's sky ends between the seed bar and the field, and the window stops just under the control row.

## 0.1.8

- The farm scene adds display brightness, the microphone, media keys and Wi-Fi. The mute pumpkin sits beside the seed bar.
- A scene can keep a short note of its own. The farm remembers which plot grows what, and opening reads the mute back. A muted device still reports its level.

## 0.1.7

- Installing a catalog scene no longer asks api.github.com for the branch tip, so a shared address that has used its 60 requests still installs.

## 0.1.6

- Installing a catalog scene no longer reports the page as too large. The app reads the branch tip instead of the commit patch.

## 0.1.5

- Nook checks for a new version and can install it. The tray menu and the About page both open the update window.
- Catalog scenes install from `scenes/<id>`, matching the catalog. Install this one by hand: 0.1.4 cannot update itself.
- The settings page opens again. Its update check was missing from the page bridge.

## 0.1.4

- The about page scrolls, and its mark is the pixel N.
- The about page no longer describes the Home pad's axes.
- Open Market goes to the market page instead of asking for a link.
