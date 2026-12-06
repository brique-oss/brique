// Draws the README header, light and dark, with the Brique logo of launcher/web_ui_static/favicon.svg on a transparent
// background, so the logo is the same everywhere.
import { readFileSync, writeFileSync } from "node:fs";
import { fileURLToPath } from "node:url";
import { FAVICON, placedIconRects } from "./shortcut.mjs";

const landing = fileURLToPath(new URL("../docs/assets/landing/", import.meta.url));
const logo = placedIconRects(readFileSync(FAVICON, "utf8"), 590, 30, 260);

// The full stop of the wordmark is a brick: the orange of the logo, with its outline.
const brick = `<rect x="306" y="117" width="24" height="15" fill="#f5d0b4" stroke="#67748b" stroke-width="2.4"/>`;

for (const [file, text, motto] of [["hero.svg", "#354352", "#527EA9"], ["hero-dark.svg", "#E4EDF5", "#A9C9E6"]]) {
  writeFileSync(landing + file, `<svg xmlns="http://www.w3.org/2000/svg" width="900" height="320" viewBox="0 0 900 320" role="img"><title>Brique — a world made of composable responsibilities</title>` +
    `<g>${logo}</g><g font-family="Verdana,Arial,sans-serif" fill="${text}"><text x="45" y="132" font-size="78" font-weight="700" letter-spacing="-5">brique</text>${brick}` +
    `<text x="49" y="169" font-size="18">An executable architecture</text><text x="49" y="193" font-size="18">for a shared world.</text>` +
    `<text x="49" y="252" font-size="12" fill="${motto}" letter-spacing="1.5">COMPOSE · UNDERSTAND · TRANSFORM</text></g></svg>\n`);
}
