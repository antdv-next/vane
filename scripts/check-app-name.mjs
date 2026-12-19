/**
 * Guards the Windows self-update chain against executable renames.
 *
 * mygo's updater deliberately keeps the name of the *running* executable when
 * it installs an update (updater.go, swapFiles): "The executable the app runs
 * from stays, whatever the new version calls its own". If a release changes
 * `name` in mygo.config.ts, the new Windows archive carries a differently
 * named .exe, the updater leaves the old running exe in place, and installed
 * apps keep running the old version while the update window offers the new
 * one forever. That is exactly what broke 0.0.22 -> 0.0.23 (x-chat.exe ->
 * Vane.exe) on Windows.
 *
 * BASELINE is the executable name shipped in current releases. Changing it is
 * only allowed together with an explicit migration path (a setup installer
 * that replaces the old exe and rewrites shortcuts) and an update of this
 * baseline in the same change.
 */
import { readFileSync } from "node:fs";

const BASELINE = "Vane";

const config = readFileSync(new URL("../mygo.config.ts", import.meta.url), "utf8");
const match = config.match(/^\s*name:\s*["']([^"']+)["']\s*,?\s*$/m);

if (!match) {
  console.error("check-app-name: could not read `name` from mygo.config.ts");
  process.exit(1);
}

const actual = match[1];
if (actual !== BASELINE) {
  console.error(
    `check-app-name: mygo.config.ts name is "${actual}", but the release baseline is "${BASELINE}".\n` +
      `Renaming the app renames the Windows executable and silently breaks in-app self-update ` +
      `for every installed user (mygo keeps the running exe's name on update). If this rename ` +
      `is intentional, ship a migration installer and update BASELINE in this script in the ` +
      `same change.`,
  );
  process.exit(1);
}

console.log(`check-app-name: OK (${actual}.exe stays stable across releases)`);
