# site

gantry's own website, at `gantry.<domain>` (public): what gantry is, why
it's built the way it is, the launch tool, and what's built in (D76). It's
a static experiment, so launch builds nothing and Caddy serves `public/`
as files.

- `public/index.html`, `public/launch/index.html`, `public/built-in/index.html`:
  the three pages, hand-written HTML sharing `public/style.css`. No build
  step, no framework. The only script sets the footer's year.
- **Brand:** the colours and type follow `brand/README.md`. The favicons are
  copies of `brand/`, and the font is the status page's copy of Space
  Grotesk (OFL, `public/fonts/OFL.txt`). A launch build sees only this
  folder, so they're copies, and `scripts/ci/site-check.sh` fails when one
  drifts from its original.
- **The status page screenshot** (`public/img/status-*.png`) is rendered
  from the status experiment's sample data (`experiments/status/testdata/ok.json`),
  never the live box. After changing the status page, run
  `experiments/site/screenshot.sh` on a Mac with Chrome to redo both.

To preview locally: `cd experiments/site/public && python3 -m http.server`,
then open http://localhost:8000/.
