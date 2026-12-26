import { describe, expect, it } from "vitest";
import { breadcrumbs, isWindowsPath, joinPath, rootLabel, splitPath } from "./dirPaths";

const TWO_DRIVES = ["C:\\", "D:\\"];
const HOME = "C:\\Users\\carl";

describe("isWindowsPath", () => {
  it("accepts both host separators and UNC, and leaves posix paths alone", () => {
    expect(isWindowsPath("C:\\Users")).toBe(true);
    expect(isWindowsPath("C:/Users")).toBe(true);
    expect(isWindowsPath("C:")).toBe(true);
    expect(isWindowsPath("\\\\nas\\share")).toBe(true);
    expect(isWindowsPath("/Users/carl")).toBe(false);
    expect(isWindowsPath("~")).toBe(false);
  });
});

describe("splitPath", () => {
  it("anchors a drive path at the volume root", () => {
    expect(splitPath("C:\\Users\\carl\\dev")).toEqual({ root: "C:\\", segments: ["Users", "carl", "dev"] });
    expect(splitPath("c:\\")).toEqual({ root: "C:\\", segments: [] });
    expect(splitPath("C:/Users/carl")).toEqual({ root: "C:/", segments: ["Users", "carl"] });
  });

  it("anchors a UNC path at the share, which is as high as it goes", () => {
    expect(splitPath("\\\\nas\\share\\proj")).toEqual({ root: "\\\\nas\\share", segments: ["proj"] });
  });

  it("anchors a posix path at / and preserves literal backslashes", () => {
    expect(splitPath("/a/b")).toEqual({ root: "/", segments: ["a", "b"] });
    expect(splitPath("/srv/a\\b/c")).toEqual({ root: "/", segments: ["srv", "a\\b", "c"] });
    expect(splitPath("/")).toEqual({ root: "/", segments: [] });
  });
});

describe("joinPath", () => {
  it("keeps the host separator without doubling it", () => {
    expect(joinPath("C:\\", "Users")).toBe("C:\\Users");
    expect(joinPath("C:\\Users", "carl")).toBe("C:\\Users\\carl");
    expect(joinPath("C:", "Users")).toBe("C:\\Users");
    expect(joinPath("C:/Users", "carl")).toBe("C:/Users/carl");
    expect(joinPath("/", "opt")).toBe("/opt");
    expect(joinPath("/opt", "app")).toBe("/opt/app");
    expect(joinPath("", "opt")).toBe("opt");
  });
});

describe("rootLabel", () => {
  it("reads like Explorer", () => {
    expect(rootLabel("C:\\")).toBe("C:");
    expect(rootLabel("\\\\nas\\share")).toBe("\\\\nas\\share");
    expect(rootLabel("/")).toBe("/");
  });
});

describe("breadcrumbs", () => {
  it("walks a windows path back to the volume and offers the other drives", () => {
    expect(breadcrumbs("C:\\Users\\carl\\dev\\x-chat", { home: HOME, roots: TWO_DRIVES })).toEqual([
      { label: "此电脑", path: "", roots: true },
      { label: "~", path: "C:\\Users\\carl" },
      { label: "dev", path: "C:\\Users\\carl\\dev" },
      { label: "x-chat", path: "C:\\Users\\carl\\dev\\x-chat" },
    ]);
  });

  it("keeps every ancestor clickable outside the home directory", () => {
    expect(breadcrumbs("D:\\work\\proj", { home: HOME, roots: TWO_DRIVES })).toEqual([
      { label: "此电脑", path: "", roots: true },
      { label: "D:", path: "D:\\" },
      { label: "work", path: "D:\\work" },
      { label: "proj", path: "D:\\work\\proj" },
    ]);
  });

  it("ends at the drive root instead of stranding the user on one volume", () => {
    expect(breadcrumbs("C:\\", { home: HOME, roots: TWO_DRIVES })).toEqual([
      { label: "此电脑", path: "", roots: true },
      { label: "C:", path: "C:\\" },
    ]);
  });

  it("matches home case-insensitively and hides the volume list for a single drive", () => {
    expect(breadcrumbs("c:\\users\\CARL\\dev", { home: HOME, roots: TWO_DRIVES }).map((c) => c.label)).toEqual([
      "此电脑",
      "~",
      "dev",
    ]);
    expect(breadcrumbs(HOME, { home: HOME, roots: ["C:\\"] })).toEqual([
      { label: "~", path: "C:\\Users\\carl" },
    ]);
  });

  it("folds home even when the two paths spell separators differently", () => {
    expect(breadcrumbs("C:/Users/carl/dev", { home: HOME, roots: TWO_DRIVES })).toEqual([
      { label: "此电脑", path: "", roots: true },
      { label: "~", path: "C:/Users/carl" },
      { label: "dev", path: "C:/Users/carl/dev" },
    ]);
  });

  it("keeps posix paths folding at home and rooted at /", () => {
    expect(breadcrumbs("/Users/carl/dev", { home: "/Users/carl", roots: ["/"] })).toEqual([
      { label: "~", path: "/Users/carl" },
      { label: "dev", path: "/Users/carl/dev" },
    ]);
    expect(breadcrumbs("/opt/app", { home: "/Users/carl", roots: ["/"] })).toEqual([
      { label: "/", path: "/" },
      { label: "opt", path: "/opt" },
      { label: "app", path: "/opt/app" },
    ]);
    expect(breadcrumbs("", { home: "/Users/carl", roots: ["/"] })).toEqual([]);
  });

  it("offers the volume list from a UNC share even on a single-drive Windows host", () => {
    expect(breadcrumbs("\\\\nas\\share\\proj", { home: HOME, roots: ["C:\\"] })).toEqual([
      { label: "此电脑", path: "", roots: true },
      { label: "\\\\nas\\share", path: "\\\\nas\\share" },
      { label: "proj", path: "\\\\nas\\share\\proj" },
    ]);
  });
});
