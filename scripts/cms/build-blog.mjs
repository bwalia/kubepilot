#!/usr/bin/env node
/**
 * Build static blog HTML for pages.kubepilot.org from:
 *   1) local post packs under docs/blog/posts/<slug>/{meta.json,body.html}
 *   2) published posts from opsapi public CMS (when the namespace exists)
 *
 * Opsapi wins on slug collision (CMS is the live catalogue once seeded).
 * Local-only posts still ship so the blog works before the kubepilot namespace exists.
 *
 * Usage:
 *   node scripts/cms/build-blog.mjs
 *   node scripts/cms/build-blog.mjs --out docs/blog
 *   OPSAPI_URL=… CMS_NAMESPACE=kubepilot node scripts/cms/build-blog.mjs
 */
import fs from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";
import {
  buildArchiveTree,
  currentPeriods,
  formatDayShort,
  monthName,
  parseDate,
  recentWeeks,
  relatedPosts,
  relatedSitePages,
  slugifyHeadings,
  weeksWithPosts,
} from "./blog-archive.mjs";

const __dirname = path.dirname(fileURLToPath(import.meta.url));
const ROOT = path.resolve(__dirname, "../..");
const BLOG_DIR = path.join(ROOT, "docs/blog");
const POSTS_DIR = path.join(BLOG_DIR, "posts");
const CONFIG = JSON.parse(fs.readFileSync(path.join(BLOG_DIR, "config.json"), "utf8"));

const outArg = process.argv.indexOf("--out");
const OUT_DIR = path.resolve(ROOT, outArg >= 0 ? process.argv[outArg + 1] : "docs/blog");

const OPSAPI = (process.env.OPSAPI_URL || CONFIG.opsapiUrl || "").replace(/\/?$/, "/");
const NS = process.env.CMS_NAMESPACE || CONFIG.namespace || "kubepilot";
const SITE_URL = (CONFIG.siteUrl || "https://pages.kubepilot.org").replace(/\/$/, "");

function esc(s) {
  return String(s ?? "")
    .replace(/&/g, "&amp;")
    .replace(/</g, "&lt;")
    .replace(/>/g, "&gt;")
    .replace(/"/g, "&quot;");
}

function ensureDir(d) {
  fs.mkdirSync(d, { recursive: true });
}

function loadLocalPosts() {
  if (!fs.existsSync(POSTS_DIR)) return [];
  const posts = [];
  for (const slug of fs.readdirSync(POSTS_DIR)) {
    const dir = path.join(POSTS_DIR, slug);
    if (!fs.statSync(dir).isDirectory()) continue;
    const metaPath = path.join(dir, "meta.json");
    const bodyPath = path.join(dir, "body.html");
    if (!fs.existsSync(metaPath) || !fs.existsSync(bodyPath)) {
      console.warn(`skip ${slug}: need meta.json + body.html`);
      continue;
    }
    const meta = JSON.parse(fs.readFileSync(metaPath, "utf8"));
    const status = meta.status || "published";
    if (status !== "published") continue;
    posts.push({
      source: "local",
      title: meta.title,
      slug: meta.slug || slug,
      excerpt: meta.excerpt || "",
      content_html: fs.readFileSync(bodyPath, "utf8"),
      published_at: meta.published_at || "",
      reading_minutes: meta.reading_minutes || estimateMinutes(fs.readFileSync(bodyPath, "utf8")),
      author_name: meta.author_name || CONFIG.authorDefault || "KubePilot",
      tags: (meta.tags || []).map((t) => (typeof t === "string" ? { name: t, slug: slugify(t) } : t)),
      featured_image_url: meta.featured_image_url || null,
      seo_title: meta.seo_title || meta.title,
      seo_description: meta.seo_description || meta.excerpt || "",
      seo_keywords: meta.seo_keywords || "",
    });
  }
  return posts;
}

function slugify(text) {
  return String(text || "")
    .toLowerCase()
    .replace(/[^\w]+/g, "-")
    .replace(/^-|-$/g, "");
}

function estimateMinutes(html) {
  const text = html.replace(/<[^>]+>/g, " ").replace(/\s+/g, " ").trim();
  return Math.max(1, Math.round(text.split(/\s+/).length / 220));
}

async function fetchOpsapiPosts() {
  if (!OPSAPI || process.env.SKIP_OPSAPI === "1") return [];
  const posts = [];
  try {
    for (let page = 1, total = 1; page <= total; page++) {
      const url = `${OPSAPI}api/v2/public/cms/${NS}/posts?page=${page}&perPage=50`;
      const res = await fetch(url, { headers: { Accept: "application/json" } });
      if (!res.ok) {
        if (res.status === 404) {
          console.warn(`opsapi namespace "${NS}" not found — building from local posts only`);
          return [];
        }
        console.warn(`opsapi list failed (${res.status}) — local posts only`);
        return [];
      }
      const body = await res.json();
      total = body.meta?.totalPages || 1;
      for (const summary of body.data || []) {
        const detailRes = await fetch(
          `${OPSAPI}api/v2/public/cms/${NS}/posts/${encodeURIComponent(summary.slug)}`,
          { headers: { Accept: "application/json" } },
        );
        if (!detailRes.ok) continue;
        const detail = await detailRes.json();
        const p = detail.data || detail;
        posts.push({
          source: "opsapi",
          title: p.title,
          slug: p.slug,
          excerpt: p.excerpt || "",
          content_html: p.content_html || "",
          published_at: (p.published_at || "").slice(0, 10),
          reading_minutes: p.reading_minutes || estimateMinutes(p.content_html || ""),
          author_name: p.author_name || CONFIG.authorDefault || "KubePilot",
          tags: p.tags || [],
          featured_image_url: p.featured_image_url || null,
          seo_title: p.seo_title || p.title,
          seo_description: p.seo_description || p.excerpt || "",
          seo_keywords: p.seo_keywords || "",
        });
      }
    }
  } catch (err) {
    console.warn(`opsapi fetch error: ${err.message} — local posts only`);
    return [];
  }
  return posts;
}

function mergePosts(local, remote) {
  const bySlug = new Map();
  for (const p of local) bySlug.set(p.slug, p);
  for (const p of remote) bySlug.set(p.slug, p); // opsapi wins
  return [...bySlug.values()].sort((a, b) => String(b.published_at).localeCompare(String(a.published_at)));
}

function formatDate(iso) {
  if (!iso) return "";
  const d = new Date(iso.includes("T") ? iso : `${iso}T00:00:00Z`);
  if (Number.isNaN(d.getTime())) return iso;
  return d.toLocaleDateString("en-GB", { year: "numeric", month: "short", day: "numeric" });
}

function sharedHead({ title, description, canonical, keywords, base = "" }) {
  return `<!doctype html>
<html lang="en">
  <head>
    <meta charset="UTF-8" />
    <meta name="viewport" content="width=device-width, initial-scale=1.0" />
    <title>${esc(title)}</title>
    <meta name="description" content="${esc(description)}" />
    ${keywords ? `<meta name="keywords" content="${esc(keywords)}" />` : ""}
    <link rel="canonical" href="${esc(canonical)}" />
    <meta name="theme-color" content="#f4f7f6" />
    <meta name="color-scheme" content="light dark" />
    <script>
      (function(){try{var t=localStorage.getItem('kubepilot-theme');if(t==='dark'||t==='light'){document.documentElement.setAttribute('data-theme',t);}}catch(e){}})();
    </script>
    <link rel="preconnect" href="https://fonts.googleapis.com" />
    <link rel="preconnect" href="https://fonts.gstatic.com" crossorigin />
    <link href="https://fonts.googleapis.com/css2?family=JetBrains+Mono:wght@400;500&family=Poppins:wght@400;500;600;700&family=Unbounded:wght@500;700&display=swap" rel="stylesheet" />
    <link rel="stylesheet" href="${base}assets/blog.css" />
  </head>`;
}

function nav(active, base = "") {
  return `
    <header class="nav">
      <div class="wrap nav-inner">
        <a href="${base}../index.html" class="logo" aria-label="KubePilot home"><span class="logo-mark"><svg viewBox="0 0 24 24" aria-hidden="true"><polygon points="3 11 22 2 13 21 11 13 3 11"/></svg></span><span class="logo-text">Kube<span>Pilot</span></span></a>
        <nav class="nav-links">
          <a href="${base}../index.html#modes">Modes</a>
          <a href="${base}../index.html#features">Features</a>
          <a href="${base}../index.html#install">Install</a>
          <a href="${base}./index.html"${active === "blog" ? ' aria-current="page"' : ""}>Blog</a>
          <a href="https://github.com/bwalia/kubepilot#readme">Docs</a>
        </nav>
        <div class="nav-actions">
          <button type="button" class="theme-toggle" id="theme-toggle" aria-label="Toggle theme">
            <span class="label">Daylight</span>
          </button>
          <a href="https://github.com/bwalia/kubepilot" class="btn btn-gh">GitHub</a>
        </div>
      </div>
    </header>`;
}

function footer(base = "") {
  return `
    <footer class="footer">
      <div class="wrap">
        KubePilot &copy; 2025&ndash;2026 &middot;
        <a href="${base}./index.html">Blog</a> &middot;
        <a href="${base}archive/">Archive</a> &middot;
        <a href="${base}../privacy.html">Privacy</a> &middot;
        <a href="https://github.com/bwalia/kubepilot">GitHub</a> &middot;
        Sponsored by <a href="https://www.workstation.co.uk/en" rel="noopener">Workstation</a>
      </div>
    </footer>
    <script src="${base}assets/theme.js"></script>`;
}

function renderIndex(posts) {
  const cards = posts.length
    ? posts
        .map(
          (p) => `
        <a class="post-card" href="./${esc(p.slug)}.html">
          <div class="tags">${(p.tags || [])
            .map((t) => `<span class="tag">${esc(t.name || t)}</span>`)
            .join("")}</div>
          <h2>${esc(p.title)}</h2>
          <p>${esc(p.excerpt)}</p>
          <div class="meta">
            <span>${esc(formatDate(p.published_at))}</span>
            <span>&middot;</span>
            <span>~${esc(p.reading_minutes)} min read</span>
            <span class="read">Read article &rarr;</span>
          </div>
        </a>`,
        )
        .join("\n")
    : `<p class="empty">No published posts yet. Add a pack under <code>docs/blog/posts/</code> or publish via opsapi.</p>`;

  return `${sharedHead({
    title: "Blog | KubePilot",
    description:
      "Guides and deep-dives on Kubernetes operations, MLOps, GitOps, and AI-assisted troubleshooting from the KubePilot team.",
    canonical: `${SITE_URL}/blog/`,
  })}
  <body>
    ${nav("blog")}
    <main>
      <section class="head">
        <div class="wrap">
          <span class="eyebrow">KubePilot Blog</span>
          <h1>Kubernetes, MLOps &amp; AI Ops</h1>
          <p>Practical guides on running Kubernetes and machine learning in production — GitOps, troubleshooting, and AI-assisted operations.</p>
          <p class="head-links"><a href="./archive/">Browse the full archive &rarr;</a></p>
        </div>
      </section>
      <section class="wrap posts">${cards}</section>
    </main>
    ${footer()}
  </body>
</html>
`;
}

// ── Blog sidebar (Blog Sidebar Standard v1) ──────────────────────────────────
// Every generated post gets: On this page · Blog archive · Recent weeks ·
// View full archive · Related links. Data comes from the merged post list, so
// counts/links update on every build. Archive pages are generated statically
// under archive/ (all, year, month, week), paginated.

const ARCHIVE_PAGE_SIZE = 20;
const CHEVRON = `<svg viewBox="0 0 24 24" width="14" height="14" aria-hidden="true"><path d="M9 6l6 6-6 6" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"/></svg>`;

function tagName(t) {
  return typeof t === "string" ? t : t.name || t.slug || "";
}

function count(n) {
  return `<span class="sb-count" aria-label="${n} post${n === 1 ? "" : "s"}">${n}</span>`;
}

function renderTocList(toc) {
  return `<ul class="toc-list">${toc
    .map(
      (h) =>
        `<li class="toc-l${h.level}"><a href="#${esc(h.id)}">${esc(h.text)}</a></li>`,
    )
    .join("")}</ul>`;
}

/** active: { year, month } to highlight (current post or current archive filter). */
function renderArchiveTree(ctx, base, active = {}) {
  const { tree, periods } = ctx;
  const wk = periods.week;
  const mo = periods.month;
  const weekLink = wk.count
    ? `<a href="${base}archive/week/${wk.start}/">${esc(wk.label)}</a>`
    : `<span>${esc(wk.label)}</span>`;
  const monthLink = mo.count
    ? `<a href="${base}archive/${mo.year}/${mo.mm}/">${esc(mo.label)}</a>`
    : `<span>${esc(mo.label)}</span>`;
  const years = tree
    .map((y) => {
      const open = y.year === active.year;
      const id = `sb-year-${y.year}`;
      const yCur = open && !active.month && active.page ? ' aria-current="page"' : "";
      const months = y.months
        .map((m) => {
          const isActive = open && m.month === active.month;
          const cur = isActive ? (active.page ? ' aria-current="page"' : ' aria-current="true"') : "";
          return `<li class="sb-row${isActive ? " is-active" : ""}"><a href="${base}archive/${y.year}/${m.mm}/"${cur}>${esc(monthName(m.month))}</a>${count(m.count)}</li>`;
        })
        .join("");
      return `<li class="sb-year${open ? " is-active" : ""}">
            <div class="sb-row">
              <button type="button" class="sb-toggle" aria-expanded="${open}" aria-controls="${id}" aria-label="Show months in ${y.year}">${CHEVRON}</button>
              <a href="${base}archive/${y.year}/"${yCur}>${y.year}</a>${count(y.count)}
            </div>
            <ul class="sb-months" id="${id}"${open ? "" : " hidden"}>${months}</ul>
          </li>`;
    })
    .join("");
  return `<nav class="sb-section sb-archive" aria-label="Blog archive">
        <h2 class="sb-title">Blog archive</h2>
        <ul class="sb-periods">
          <li class="sb-row"><span class="sb-k">This week</span>${weekLink}${count(wk.count)}</li>
          <li class="sb-row"><span class="sb-k">This month</span>${monthLink}${count(mo.count)}</li>
        </ul>
        <ul class="sb-years">${years}</ul>
      </nav>`;
}

function renderRecentWeeks(ctx, base, activeWeek) {
  if (!ctx.recent.length) return "";
  return `<nav class="sb-section" aria-label="Recent weeks">
        <h2 class="sb-title">Recent weeks</h2>
        <ul>${ctx.recent
          .map((w) => {
            const cur = w.start === activeWeek;
            return `<li class="sb-row${cur ? " is-active" : ""}"><a href="${base}archive/week/${w.start}/"${cur ? ' aria-current="page"' : ""}>${esc(w.label)}</a>${count(w.count)}</li>`;
          })
          .join("")}</ul>
      </nav>`;
}

function renderRelated(p, posts, base) {
  const rel = relatedPosts(p, posts, 5);
  const pages = relatedSitePages(p, CONFIG.relatedPages || [], 3);
  if (!rel.length && !pages.length) return "";
  const items = [
    ...rel.map(
      (r) =>
        `<li><a href="${base}${esc(r.slug)}.html">${esc(r.title)}</a><time datetime="${esc(r.published_at)}">${esc(formatDate(r.published_at))}</time></li>`,
    ),
    ...pages.map(
      (pg) => {
        // config URLs are relative to blog/; absolute / rooted URLs are used as-is.
        const href = /^([a-z]+:|\/)/i.test(pg.url) ? pg.url : `${base}${pg.url}`;
        return `<li class="sb-site"><a href="${esc(href)}">${esc(pg.title)}</a></li>`;
      },
    ),
  ];
  return `<nav class="sb-section sb-related" aria-label="Related links">
        <h2 class="sb-title">Related links</h2>
        <ul>${items.join("")}</ul>
      </nav>`;
}

function renderSidebar({ ctx, base, toc = [], post = null, posts = [], active = {}, activeWeek }) {
  const tocNav =
    toc.length >= 2
      ? `<nav class="sb-section sb-toc toc-nav" aria-label="On this page">
        <h2 class="sb-title">On this page</h2>
        ${renderTocList(toc)}
      </nav>`
      : "";
  return `<aside class="blog-sidebar" aria-label="Blog sidebar">
      ${tocNav}
      ${renderArchiveTree(ctx, base, active)}
      ${renderRecentWeeks(ctx, base, activeWeek)}
      <div class="sb-section sb-full"><a class="sb-full-link" href="${base}archive/">View full archive &rarr;</a></div>
      ${post ? renderRelated(post, posts, base) : ""}
    </aside>`;
}

function renderPost(p, posts, ctx) {
  const { html: body, toc } = slugifyHeadings(p.content_html || "");
  const d = parseDate(p.published_at);
  const active = d ? { year: d.getUTCFullYear(), month: d.getUTCMonth() + 1 } : {};
  const tags = (p.tags || [])
    .map((t) => `<span class="tag">${esc(tagName(t))}</span>`)
    .join("");
  const mobileToc =
    toc.length >= 2
      ? `<details class="toc-mobile">
          <summary>On this page</summary>
          <nav class="toc-nav" aria-label="On this page">${renderTocList(toc)}</nav>
        </details>`
      : "";
  return `${sharedHead({
    title: p.seo_title || `${p.title} | KubePilot Blog`,
    description: p.seo_description || p.excerpt,
    canonical: `${SITE_URL}/blog/${p.slug}.html`,
    keywords: p.seo_keywords,
  })}
  <body>
    ${nav("blog")}
    <main class="blog-layout">
      <article class="article">
        <a class="back" href="./index.html">&larr; All posts</a>
        <div class="tags">${tags}</div>
        <h1>${esc(p.title)}</h1>
        <div class="meta">
          <span>${esc(p.author_name)}</span>
          <span>&middot;</span>
          <span><time datetime="${esc(p.published_at)}">${esc(formatDate(p.published_at))}</time></span>
          <span>&middot;</span>
          <span>~${esc(p.reading_minutes)} min read</span>
        </div>
        ${p.featured_image_url ? `<img class="hero-img" src="${esc(p.featured_image_url)}" alt="" />` : ""}
        ${mobileToc}
        <div class="prose">
${body}
        </div>
      </article>
      ${renderSidebar({ ctx, base: "", toc, post: p, posts, active })}
    </main>
    ${footer()}
    <script src="assets/blog-sidebar.js" defer></script>
  </body>
</html>
`;
}

function renderPostList(list, base) {
  return `<ol class="archive-list">${list
    .map(
      (p) => `
          <li class="archive-item">
            <a class="archive-title" href="${base}${esc(p.slug)}.html">${esc(p.title)}</a>
            <div class="meta"><time datetime="${esc(p.published_at)}">${esc(formatDate(p.published_at))}</time>${
              (p.tags || []).length
                ? `<span class="tags">${p.tags.map((t) => `<span class="tag">${esc(tagName(t))}</span>`).join("")}</span>`
                : ""
            }</div>
          </li>`,
    )
    .join("")}
        </ol>`;
}

function chip(href, label, current) {
  return `<a class="chip${current ? " is-active" : ""}" href="${href}"${current ? ' aria-current="page"' : ""}>${esc(label)}</a>`;
}

function renderFilters(ctx, base, sel) {
  const years = [
    chip(`${base}archive/`, "All", !sel.year && !sel.week),
    ...ctx.tree.map((y) => chip(`${base}archive/${y.year}/`, `${y.year} (${y.count})`, sel.year === y.year && !sel.month)),
  ].join("");
  const yr = sel.year && ctx.tree.find((y) => y.year === sel.year);
  const months = yr
    ? `<div class="filter-row"><span class="filter-k">Month</span>${yr.months
        .map((m) => chip(`${base}archive/${yr.year}/${m.mm}/`, `${monthName(m.month)} (${m.count})`, sel.month === m.month))
        .join("")}</div>`
    : "";
  const weeks = ctx.recent.length
    ? `<div class="filter-row"><span class="filter-k">Week</span>${ctx.recent
        .map((w) => chip(`${base}archive/week/${w.start}/`, `${w.label} (${w.count})`, sel.week === w.start))
        .join("")}</div>`
    : "";
  return `<nav class="archive-filters" aria-label="Filter archive">
          <div class="filter-row"><span class="filter-k">Year</span>${years}</div>
          ${months}
          ${weeks}
        </nav>`;
}

/** Writes relDir/index.html (+ relDir/page/N/index.html) for a listing. */
function writeListing({ relDir, heading, lede, list, ctx, sel, active, activeWeek }) {
  const pages = Math.max(1, Math.ceil(list.length / ARCHIVE_PAGE_SIZE));
  for (let n = 1; n <= pages; n++) {
    const dir = n === 1 ? relDir : `${relDir}/page/${n}`;
    const base = "../".repeat(dir.split("/").length);
    const toListing = "../".repeat(n === 1 ? 0 : 2); // page/N → listing root
    const slice = list.slice((n - 1) * ARCHIVE_PAGE_SIZE, n * ARCHIVE_PAGE_SIZE);
    const pager =
      pages > 1
        ? `<nav class="pager" aria-label="Pagination">
          ${n > 1 ? `<a rel="prev" href="${n === 2 ? toListing || "./" : `../${n - 1}/`}">&larr; Newer</a>` : "<span></span>"}
          <span>Page ${n} of ${pages}</span>
          ${n < pages ? `<a rel="next" href="${n === 1 ? `page/${n + 1}/` : `../${n + 1}/`}">Older &rarr;</a>` : "<span></span>"}
        </nav>`
        : "";
    const title = `${heading}${n > 1 ? ` (page ${n})` : ""} | KubePilot Blog`;
    const html = `${sharedHead({
      title,
      description: `${heading} — KubePilot blog archive. ${lede}`,
      canonical: `${SITE_URL}/blog/${dir}/`,
      base,
    })}
  <body>
    ${nav("blog", base)}
    <main class="blog-layout">
      <section class="article archive">
        <a class="back" href="${base}index.html">&larr; All posts</a>
        <span class="eyebrow">Blog archive</span>
        <h1>${esc(heading)}</h1>
        <p class="archive-lede">${esc(lede)}</p>
        ${renderFilters(ctx, base, sel)}
        ${renderPostList(slice, base)}
        ${pager}
      </section>
      ${renderSidebar({ ctx, base, active: { ...active, page: true }, activeWeek })}
    </main>
    ${footer(base)}
    <script src="${base}assets/blog-sidebar.js" defer></script>
  </body>
</html>
`;
    const outDir = path.join(OUT_DIR, dir);
    ensureDir(outDir);
    fs.writeFileSync(path.join(outDir, "index.html"), html);
  }
  return pages;
}

function plural(n) {
  return `${n} post${n === 1 ? "" : "s"}`;
}

function writeArchive(posts, ctx) {
  const archiveDir = path.join(OUT_DIR, "archive");
  fs.rmSync(archiveDir, { recursive: true, force: true });
  let pages = 0;
  pages += writeListing({
    relDir: "archive",
    heading: "Full archive",
    lede: `All ${plural(posts.length)}, newest first.`,
    list: posts,
    ctx,
    sel: {},
    active: {},
  });
  for (const y of ctx.tree) {
    pages += writeListing({
      relDir: `archive/${y.year}`,
      heading: `${y.year}`,
      lede: `${plural(y.count)} published in ${y.year}.`,
      list: y.posts,
      ctx,
      sel: { year: y.year },
      active: { year: y.year },
    });
    for (const m of y.months) {
      pages += writeListing({
        relDir: `archive/${y.year}/${m.mm}`,
        heading: `${monthName(m.month)} ${y.year}`,
        lede: `${plural(m.count)} published in ${monthName(m.month)} ${y.year}.`,
        list: m.posts,
        ctx,
        sel: { year: y.year, month: m.month },
        active: { year: y.year, month: m.month },
      });
    }
  }
  for (const w of ctx.allWeeks) {
    pages += writeListing({
      relDir: `archive/week/${w.start}`,
      heading: w.label,
      lede: `${plural(w.count)} published in the week starting Monday ${formatDayShort(w.start)}.`,
      list: w.posts,
      ctx,
      sel: { week: w.start },
      active: {},
      activeWeek: w.start,
    });
  }
  return pages;
}

function buildNow() {
  // BLOG_BUILD_DATE=YYYY-MM-DD pins "This week / This month" for reproducible builds.
  return parseDate(process.env.BLOG_BUILD_DATE) || new Date();
}

async function main() {
  ensureDir(OUT_DIR);
  ensureDir(path.join(OUT_DIR, "assets"));

  // Copy shared assets next to generated HTML
  const assetsSrc = path.join(BLOG_DIR, "assets");
  for (const f of ["blog.css", "theme.js", "blog-sidebar.js"]) {
    const src = path.join(assetsSrc, f);
    if (fs.existsSync(src)) fs.copyFileSync(src, path.join(OUT_DIR, "assets", f));
  }

  const local = loadLocalPosts();
  const remote = await fetchOpsapiPosts();
  const posts = mergePosts(local, remote);
  console.log(`Building ${posts.length} posts (local=${local.length}, opsapi=${remote.length}) → ${OUT_DIR}`);
  if (posts.some((p) => p.slug === "archive")) {
    console.warn('warning: a post slug "archive" sits next to the archive/ directory — rename it');
  }

  // One post index feeds every sidebar and archive page in this build.
  const ctx = {
    tree: buildArchiveTree(posts),
    periods: currentPeriods(posts, buildNow()),
    recent: recentWeeks(posts, 4),
    allWeeks: weeksWithPosts(posts),
  };

  fs.writeFileSync(path.join(OUT_DIR, "index.html"), renderIndex(posts));
  for (const p of posts) {
    fs.writeFileSync(path.join(OUT_DIR, `${p.slug}.html`), renderPost(p, posts, ctx));
  }
  const archivePages = writeArchive(posts, ctx);
  console.log(`Archive: ${archivePages} pages under ${path.join(OUT_DIR, "archive")}`);

  // Drop stale generated HTML that is not a current slug and not index
  for (const f of fs.readdirSync(OUT_DIR)) {
    if (!f.endsWith(".html") || f === "index.html") continue;
    const slug = f.replace(/\.html$/, "");
    if (!posts.some((p) => p.slug === slug)) {
      // Keep nothing from the old hand-written dark theme once regenerated
      if (f === "kubeflow-argocd-mlops.html") continue; // regenerated above
    }
  }

  console.log("Done.");
}

main().catch((err) => {
  console.error(err);
  process.exit(1);
});
