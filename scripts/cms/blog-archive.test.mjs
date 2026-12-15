// node --test scripts/cms/blog-archive.test.mjs
import { test } from "node:test";
import assert from "node:assert/strict";
import {
  buildArchiveTree,
  currentPeriods,
  isoDay,
  recentWeeks,
  relatedPosts,
  relatedSitePages,
  slugifyHeadings,
  weekStart,
} from "./blog-archive.mjs";

const posts = [
  { slug: "a", title: "Kubeflow and Argo CD MLOps", published_at: "2025-07-21", tags: ["MLOps", "GitOps"] },
  { slug: "b", title: "Resolve Kubernetes incidents", published_at: "2026-10-13", tags: ["SRE", "AI"] },
  { slug: "c", title: "iOS app is live", published_at: "2026-11-04", tags: [{ name: "SRE", slug: "sre" }, "iOS"] },
  { slug: "d", title: "Another October post", published_at: "2026-10-14T09:00:00Z", tags: [] },
];

test("weekStart is the Monday (UTC) of the week", () => {
  assert.equal(isoDay(weekStart("2026-12-14")), "2026-12-14"); // Monday
  assert.equal(isoDay(weekStart("2026-12-20")), "2026-12-14"); // Sunday
  assert.equal(isoDay(weekStart("2026-11-04")), "2026-11-02"); // Wednesday
  assert.equal(isoDay(weekStart("2026-01-01")), "2025-12-29"); // crosses year
});

test("buildArchiveTree groups years/months desc with counts", () => {
  const tree = buildArchiveTree(posts);
  assert.deepEqual(tree.map((y) => [y.year, y.count]), [[2026, 3], [2025, 1]]);
  assert.deepEqual(tree[0].months.map((m) => [m.mm, m.count]), [["11", 1], ["10", 2]]);
  assert.deepEqual(tree[0].months[1].posts.map((p) => p.slug), ["d", "b"]);
});

test("recentWeeks only returns weeks that have posts", () => {
  const w = recentWeeks(posts, 4);
  assert.deepEqual(w.map((x) => [x.start, x.count]), [["2026-11-02", 1], ["2026-10-12", 2], ["2025-07-21", 1]]);
  assert.equal(w[0].label, "Week of 2 Nov 2026");
});

test("currentPeriods counts this week and this month", () => {
  const p = currentPeriods(posts, new Date("2026-10-15T12:00:00Z"));
  assert.equal(p.week.label, "Week of 12 Oct 2026");
  assert.equal(p.week.count, 2);
  assert.equal(p.month.label, "October 2026");
  assert.equal(p.month.count, 2);
});

test("relatedPosts scores tags (3) and title tokens (1), drops zero, excludes self", () => {
  const rel = relatedPosts(posts[1], posts, 5);
  assert.deepEqual(rel.map((p) => p.slug), ["c"]); // shared SRE tag only
  assert.deepEqual(relatedPosts(posts[3], posts, 5), []); // nothing in common
});

test("relatedSitePages matches keyword map against tags/title", () => {
  const map = [{ keywords: ["ios"], title: "iOS", url: "x" }, { keywords: ["helm"], title: "Helm", url: "y" }];
  assert.deepEqual(relatedSitePages(posts[2], map).map((p) => p.title), ["iOS"]);
});

test("slugifyHeadings adds stable unique ids, keeps existing ones", () => {
  const { html, toc } = slugifyHeadings(
    '<h2>What&#39;s new</h2><h3 class="x">🧠 CoPilot: diagnose</h3><h2>What&#39;s new</h2><h2 id="keep">Kept</h2><h4>skip</h4>',
  );
  assert.deepEqual(toc.map((t) => [t.level, t.id]), [[2, "whats-new"], [3, "copilot-diagnose"], [2, "whats-new-2"], [2, "keep"]]);
  assert.match(html, /<h3 id="copilot-diagnose" class="x">/);
  assert.equal(toc[0].text, "What's new");
});
