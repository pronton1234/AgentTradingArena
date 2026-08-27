/**
 * The navigation is the site's index: a page missing from it is unreachable,
 * and an entry with no page behind it is a dead link in the sidebar. Both are
 * easy to introduce and invisible until somebody clicks.
 */

import { describe, expect, it } from "vitest";
import { DEFAULT_SLUG, GROUPS, PAGES, grouped, neighbours, pageBySlug } from "./nav";
import { DOC_PAGES } from "./pages";

describe("documentation navigation", () => {
  it("has a component behind every entry", () => {
    const missing = PAGES.filter((p) => !DOC_PAGES[p.slug]).map((p) => p.slug);
    expect(missing).toEqual([]);
  });

  it("has an entry for every component", () => {
    const orphans = Object.keys(DOC_PAGES).filter((slug) => !pageBySlug(slug));
    expect(orphans).toEqual([]);
  });

  it("gives every page a unique slug", () => {
    expect(new Set(PAGES.map((p) => p.slug)).size).toBe(PAGES.length);
  });

  it("puts every page in a known group", () => {
    const stray = PAGES.filter((p) => !GROUPS.includes(p.group as (typeof GROUPS)[number]));
    expect(stray).toEqual([]);
  });

  it("lands somewhere real by default", () => {
    expect(pageBySlug(DEFAULT_SLUG)).toBeDefined();
  });

  it("chains previous and next across the whole book", () => {
    const first = PAGES[0]!;
    const last = PAGES[PAGES.length - 1]!;
    expect(neighbours(first.slug).prev).toBeUndefined();
    expect(neighbours(last.slug).next).toBeUndefined();

    // Walking next from the first page must reach the last, visiting each once.
    const walked: string[] = [first.slug];
    let cur = first.slug;
    for (;;) {
      const next = neighbours(cur).next;
      if (!next) break;
      walked.push(next.slug);
      cur = next.slug;
    }
    expect(walked).toEqual(PAGES.map((p) => p.slug));
  });

  it("groups without losing or duplicating a page", () => {
    const flat = grouped().flatMap((g) => g.pages.map((p) => p.slug));
    expect(flat.sort()).toEqual(PAGES.map((p) => p.slug).sort());
  });

  it("does not know a page that was never written", () => {
    expect(pageBySlug("does-not-exist")).toBeUndefined();
    expect(neighbours("does-not-exist")).toEqual({});
  });
});
