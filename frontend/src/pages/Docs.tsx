/**
 * The documentation site.
 *
 * Three columns: what there is to read, the reading, and where you are in it.
 * The middle column is the only one that changes between pages, so the sidebar
 * keeps its scroll position and the site reads as one book rather than a set of
 * separate pages that happen to share a header.
 *
 * The "On this page" rail is read out of the rendered DOM rather than declared
 * per page. A page that adds a section gets an entry for it without anybody
 * having to remember, and one that removes a section cannot leave a dead anchor
 * behind.
 */

import { useEffect, useMemo, useRef, useState } from "react";
import { DEFAULT_SLUG, PAGES, grouped, neighbours, pageBySlug } from "../docs/nav";
import { DOC_PAGES } from "../docs/pages";
import type { DocContext } from "../docs/pages";

interface Heading {
  id: string;
  text: string;
  level: number;
}

export function Docs({
  slug,
  onNavigate,
  onBuildAgent,
  onBacktest,
}: {
  slug: string;
  onNavigate: (slug: string) => void;
  onBuildAgent: () => void;
  onBacktest: () => void;
}) {
  const page = pageBySlug(slug) ?? pageBySlug(DEFAULT_SLUG)!;
  const Body = DOC_PAGES[page.slug];
  const { prev, next } = neighbours(page.slug);

  const scroller = useRef<HTMLDivElement>(null);
  const article = useRef<HTMLDivElement>(null);
  const [headings, setHeadings] = useState<Heading[]>([]);
  const [active, setActive] = useState<string>("");
  const [filter, setFilter] = useState("");
  const [navOpen, setNavOpen] = useState(false);

  // A new page is a new document: start at the top, not wherever the last one
  // happened to be scrolled to.
  useEffect(() => {
    scroller.current?.scrollTo({ top: 0 });
    setNavOpen(false);
  }, [page.slug]);

  // Collect the headings the page actually rendered. The timeout lets pages
  // that fetch their contract fixtures paint first.
  useEffect(() => {
    const collect = () => {
      const found = Array.from(
        article.current?.querySelectorAll<HTMLElement>("[data-doc-heading]") ?? [],
      ).map((el) => ({
        id: el.id,
        text: el.textContent ?? "",
        level: Number(el.dataset.docHeading ?? 2),
      }));
      setHeadings(found);
      setActive((cur) => (found.some((h) => h.id === cur) ? cur : (found[0]?.id ?? "")));
    };
    collect();
    const t = window.setTimeout(collect, 500);
    return () => window.clearTimeout(t);
  }, [page.slug]);

  // Scroll spy. The heading that most recently passed the top of the viewport
  // is the one you are reading, which is not the same as the one nearest the
  // middle: a long section should stay highlighted all the way through.
  useEffect(() => {
    const el = scroller.current;
    const first = headings[0];
    if (!el || !first) return;
    const onScroll = () => {
      const top = el.getBoundingClientRect().top + 90;
      let current = first.id;
      for (const h of headings) {
        const node = document.getElementById(h.id);
        if (node && node.getBoundingClientRect().top <= top) current = h.id;
      }
      // At the bottom of the page the last section is the one being read, even
      // though its heading never crosses the line — there is nothing below it
      // left to scroll.
      const last = headings[headings.length - 1];
      if (last && el.scrollTop + el.clientHeight >= el.scrollHeight - 4) current = last.id;
      setActive(current);
    };
    onScroll();
    el.addEventListener("scroll", onScroll, { passive: true });
    return () => el.removeEventListener("scroll", onScroll);
  }, [headings]);

  const groups = useMemo(() => {
    const q = filter.trim().toLowerCase();
    if (!q) return grouped();
    const hit = (t: string) => t.toLowerCase().includes(q);
    return grouped()
      .map((g) => ({ group: g.group, pages: g.pages.filter((p) => hit(p.title) || hit(p.blurb)) }))
      .filter((g) => g.pages.length > 0);
  }, [filter]);

  const ctx: DocContext = { onNavigate, onBuildAgent, onBacktest };

  return (
    <div className="docs-shell">
      <aside className={`docs-nav${navOpen ? " open" : ""}`}>
        <input
          value={filter}
          onChange={(e) => setFilter(e.target.value)}
          placeholder="Filter…"
          aria-label="Filter documentation"
          style={{
            width: "100%",
            padding: "6px 9px",
            marginBottom: 14,
            borderRadius: 6,
            border: "1px solid var(--rule-soft)",
            background: "var(--ground-inset)",
            color: "var(--ink)",
            fontSize: 12.5,
          }}
        />
        {groups.map((g) => (
          <div key={g.group} style={{ marginBottom: 18 }}>
            <div
              style={{
                fontSize: 10,
                letterSpacing: "0.1em",
                textTransform: "uppercase",
                color: "var(--ink-label)",
                marginBottom: 7,
                paddingLeft: 9,
              }}
            >
              {g.group}
            </div>
            {g.pages.map((p) => {
              const on = p.slug === page.slug;
              return (
                <button
                  key={p.slug}
                  onClick={() => onNavigate(p.slug)}
                  style={{
                    display: "block",
                    width: "100%",
                    textAlign: "left",
                    padding: "5px 9px",
                    marginBottom: 1,
                    borderRadius: 5,
                    fontSize: 13,
                    lineHeight: 1.4,
                    color: on ? "var(--amber-bright)" : "var(--ink-dim)",
                    background: on ? "var(--ground-float)" : "transparent",
                    borderLeft: on ? "2px solid var(--amber)" : "2px solid transparent",
                  }}
                >
                  {p.title}
                </button>
              );
            })}
          </div>
        ))}
        {groups.length === 0 && (
          <div style={{ fontSize: 12.5, color: "var(--ink-faint)", padding: "0 9px" }}>
            Nothing matches “{filter}”.
          </div>
        )}
      </aside>

      <div className="docs-main" ref={scroller}>
        <button className="docs-nav-toggle" onClick={() => setNavOpen((v) => !v)}>
          {navOpen ? "Hide contents" : "Contents"}
        </button>

        <article className="docs-article" ref={article}>
          <div
            style={{
              fontSize: 10.5,
              letterSpacing: "0.1em",
              textTransform: "uppercase",
              color: "var(--ink-label)",
              marginBottom: 9,
            }}
          >
            {page.group}
          </div>
          <h1
            className="serif"
            style={{ fontSize: 34, fontWeight: 400, lineHeight: 1.12, margin: "0 0 10px" }}
          >
            {page.title}
          </h1>
          <p style={{ margin: "0 0 30px", fontSize: 16.5, lineHeight: 1.6, color: "var(--ink-dim)" }}>
            {page.blurb}
          </p>

          {Body ? <Body ctx={ctx} /> : <p style={{ color: "var(--ink-dim)" }}>Not written yet.</p>}

          <nav
            style={{
              display: "flex",
              gap: 10,
              marginTop: 52,
              paddingTop: 18,
              borderTop: "1px solid var(--rule-soft)",
            }}
          >
            {prev ? <Turn dir="Previous" page={prev} onNavigate={onNavigate} /> : <span style={{ flex: 1 }} />}
            {next ? <Turn dir="Next" page={next} onNavigate={onNavigate} /> : <span style={{ flex: 1 }} />}
          </nav>
        </article>
      </div>

      <aside className="docs-toc">
        {headings.length > 1 && (
          <>
            <div
              style={{
                fontSize: 10,
                letterSpacing: "0.1em",
                textTransform: "uppercase",
                color: "var(--ink-label)",
                marginBottom: 9,
              }}
            >
              On this page
            </div>
            {headings.map((h) => (
              <a
                key={h.id}
                href={`#${h.id}`}
                onClick={(e) => {
                  e.preventDefault();
                  document.getElementById(h.id)?.scrollIntoView({ behavior: "smooth", block: "start" });
                }}
                style={{
                  display: "block",
                  padding: "3px 0 3px 10px",
                  marginLeft: h.level === 3 ? 10 : 0,
                  borderLeft: `1px solid ${h.id === active ? "var(--amber)" : "var(--rule-soft)"}`,
                  color: h.id === active ? "var(--ink)" : "var(--ink-faint)",
                  fontSize: 12,
                  lineHeight: 1.5,
                  textDecoration: "none",
                }}
              >
                {h.text}
              </a>
            ))}
          </>
        )}
      </aside>
    </div>
  );
}

function Turn({
  dir,
  page,
  onNavigate,
}: {
  dir: "Previous" | "Next";
  page: (typeof PAGES)[number];
  onNavigate: (slug: string) => void;
}) {
  const [hover, setHover] = useState(false);
  return (
    <button
      onClick={() => onNavigate(page.slug)}
      onMouseEnter={() => setHover(true)}
      onMouseLeave={() => setHover(false)}
      style={{
        flex: 1,
        textAlign: dir === "Next" ? "right" : "left",
        padding: "10px 13px",
        borderRadius: 8,
        border: `1px solid ${hover ? "var(--amber-dim)" : "var(--rule-soft)"}`,
        background: hover ? "var(--ground-raised)" : "transparent",
      }}
    >
      <div style={{ fontSize: 10.5, letterSpacing: "0.08em", textTransform: "uppercase", color: "var(--ink-label)" }}>
        {dir}
      </div>
      <div style={{ fontSize: 14, color: hover ? "var(--amber-bright)" : "var(--ink)", marginTop: 3 }}>
        {page.title}
      </div>
    </button>
  );
}
