/** Path helpers for the folder picker. Separators follow the host that lists the
 *  directories, which in serve mode is not necessarily the browser's platform. */

export interface DirCrumb {
  label: string;
  path: string;
  /** Opens the volume list instead of a directory; only Windows has more than one volume. */
  roots?: boolean;
}

export interface CrumbOptions {
  home?: string;
  roots?: string[];
}

/** Label for the Windows volume list, which is what the picker falls back to above a drive. */
export const COMPUTER_LABEL = "此电脑";

const DRIVE = /^[a-zA-Z]:(?:[\\/]|$)/;
const SEPS = /[\\/]+/;

export function isWindowsPath(p: string): boolean {
  return DRIVE.test(p) || p.startsWith("\\\\");
}

/** Root returns the anchor a path cannot go above, plus the entries below it. */
export function splitPath(p: string): { root: string; segments: string[] } {
  if (p.startsWith("\\\\")) {
    const parts = p.split(SEPS).filter(Boolean);
    return { root: `\\\\${parts.slice(0, 2).join("\\")}`, segments: parts.slice(2) };
  }
  if (DRIVE.test(p)) {
    const sep = sepOf(p);
    const parts = p.split(SEPS).filter(Boolean);
    return { root: `${p[0].toUpperCase()}:${sep}`, segments: parts.slice(1) };
  }
  return { root: "/", segments: p.split("/").filter(Boolean) };
}

/** True when the host offers a Windows volume distinct from path's own volume
 *  (e.g. multiple drives, or a local drive to return to from a UNC share). */
export function hasSwitchableRoots(path: string, roots: string[]): boolean {
  if (!path || !isWindowsPath(path) || roots.length === 0) return false;
  if (roots.length > 1) return true;
  const currentRoot = unify(splitPath(path).root);
  return roots.some((r) => unify(splitPath(r).root) !== currentRoot);
}

export function joinPath(dir: string, name: string): string {
  if (!dir) return name;
  if (isWindowsPath(dir) && dir.endsWith(":")) return `${dir}\\${name}`;
  const sep = sepOf(dir);
  return dir.endsWith("\\") || dir.endsWith("/") ? dir + name : dir + sep + name;
}

export function rootLabel(root: string): string {
  if (root.startsWith("\\\\")) return root;
  if (DRIVE.test(root)) return root.replace(/[\\/]+$/, "");
  return "/";
}

/** Breadcrumbs walk back from path to its volume root, folded into "~" under home. */
export function breadcrumbs(path: string, opts: CrumbOptions = {}): DirCrumb[] {
  if (!path) return [];
  const { root, segments } = splitPath(path);
  const win = isWindowsPath(path);
  const roots = opts.roots ?? [];
  const crumbs: DirCrumb[] = [];
  if (hasSwitchableRoots(path, roots)) {
    crumbs.push({ label: COMPUTER_LABEL, path: "", roots: true });
  }

  let acc = root;
  let depth = 0;
  let anchored = false;
  const home = opts.home ?? "";
  if (home && isWindowsPath(home) === win) {
    const above = splitPath(home);
    if (unify(above.root) === unify(root) && isPrefix(above.segments, segments, win)) {
      for (const seg of above.segments) acc = joinPath(acc, seg);
      depth = above.segments.length;
      crumbs.push({ label: "~", path: acc });
      anchored = true;
    }
  }
  if (!anchored) crumbs.push({ label: win ? rootLabel(root) : "/", path: root });

  for (let i = depth; i < segments.length; i++) {
    acc = joinPath(acc, segments[i]);
    crumbs.push({ label: segments[i], path: acc });
  }
  return crumbs;
}

function sepOf(p: string): string {
  return isWindowsPath(p) && p.includes("\\") ? "\\" : "/";
}

function isPrefix(head: string[], tail: string[], ci: boolean): boolean {
  return head.every((seg, i) =>
    ci ? seg.toLowerCase() === tail[i]?.toLowerCase() : seg === tail[i],
  );
}

/** unify folds the separator styles a Windows host mixes (paths come back as
 *  "C:\\x", recent dirs are stored as "C:/x") so anchors still compare. */
function unify(p: string): string {
  return p.replace(SEPS, "/").replace(/\/+$/, "").toLowerCase();
}
