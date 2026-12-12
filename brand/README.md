# gantry brand

The mark is a G whose crossbar is a gantry service arm, holding one experiment (the orange payload).

## Files

| File | Use |
|---|---|
| `gantry-mark.svg` | Primary mark on light backgrounds |
| `gantry-mark-dark.svg` | Mark on dark backgrounds |
| `gantry-mark-mono.svg` / `gantry-mark-white.svg` | One-colour versions (stamps, terminal banners) |
| `gantry-lockup.svg` / `gantry-lockup-dark.svg` | Mark + wordmark (text converted to outlines) |
| `gantry-app-icon.svg` | Rounded-tile icon for PWAs and dashboards |
| `favicon.svg` | Favicon that switches with the browser's light/dark theme |
| `favicon.ico` | 16/32/48 fallback |
| `png/` | Pre-rendered favicons, touch/PWA icons, lockup, README headers |
| `readme-header.svg` / `readme-header-dark.svg` | 1280×320 repo banners |
| `png/social-preview.png` | 1280×640 GitHub social preview (Settings → General → Social preview): the light README header on a taller Paper background |

## Colours

| Name | Hex |
|---|---|
| Ink | `#17181A` |
| Launch orange | `#D9480F` |
| Launch orange (on dark) | `#FF6B35` |
| Paper | `#F5F5F4` |

Wordmark: Space Grotesk SemiBold, −2% tracking.

## Construction

64-unit grid. Ring centred at 32,32 with radius 20 and an 8-unit stroke; terminal cut radially at 45°; crossbar on the midline ending at x=40; payload dot r=5 at 29,32. Keep at least 8 units of clear space around the mark.

## README header

```html
<picture>
  <source media="(prefers-color-scheme: dark)" srcset="brand/png/readme-header-dark.png">
  <img alt="gantry" src="brand/png/readme-header.png">
</picture>
```

## Favicon

```html
<link rel="icon" href="/favicon.svg" type="image/svg+xml">
<link rel="icon" href="/favicon.ico" sizes="48x48">
<link rel="apple-touch-icon" href="/apple-touch-icon.png">
```

## Where gantry uses it (D72)

- **The status page** (`experiments/status/`): Paper and Ink, the mark in the header, Space Grotesk for display text (bundled in `static/fonts/`, OFL), favicons, the touch icon and a web manifest. Its `static/` holds *copies* of the icons, because `go:embed` can't reach outside the experiment; `TestBrandCopies` fails when they drift. After changing an icon here, copy it there too.
- **Caddy's error page** (`files/usr/share/gantry/www/error.html`): the lockup, inlined with `currentColor`, so it follows light and dark.
- **The OS:** `gantry-mark.svg` becomes the system icon (`LOGO=gantry` in os-release), and `ANSI_COLOR` makes systemd's "Welcome to Gantry" orange. SSH logins print a line with an orange ●.
- **Orange is the brand, never a state.** On status displays, states use green, amber and crimson, kept well apart from Launch orange.

