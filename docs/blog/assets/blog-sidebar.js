/* Blog sidebar behaviour (Blog Sidebar Standard v1). Progressive enhancement:
 * every link already works without JS (ids are added at build time).
 *  - archive year expand/collapse (button[aria-expanded][aria-controls])
 *  - TOC smooth scroll (respects prefers-reduced-motion) + URL hash via replaceState
 *  - active TOC section tracking with IntersectionObserver (aria-current="true")
 */
(function () {
  "use strict";

  document.querySelectorAll(".sb-toggle[aria-controls]").forEach(function (btn) {
    btn.addEventListener("click", function () {
      var target = document.getElementById(btn.getAttribute("aria-controls"));
      if (!target) return;
      var open = btn.getAttribute("aria-expanded") === "true";
      btn.setAttribute("aria-expanded", String(!open));
      target.hidden = open;
    });
  });

  var links = Array.prototype.slice.call(document.querySelectorAll('.toc-nav a[href^="#"]'));
  if (!links.length) return;

  var reduce = window.matchMedia && window.matchMedia("(prefers-reduced-motion: reduce)").matches;
  var headings = [];
  var seen = {};
  links.forEach(function (a) {
    var id = decodeURIComponent(a.getAttribute("href").slice(1));
    var el = document.getElementById(id);
    if (el && !seen[id]) {
      seen[id] = true;
      headings.push(el);
    }
    a.addEventListener("click", function (e) {
      if (!el) return;
      e.preventDefault();
      el.scrollIntoView({ behavior: reduce ? "auto" : "smooth", block: "start" });
      if (history.replaceState) history.replaceState(null, "", "#" + id);
      setActive(id);
    });
  });

  function setActive(id) {
    links.forEach(function (a) {
      if (a.getAttribute("href") === "#" + id) a.setAttribute("aria-current", "true");
      else a.removeAttribute("aria-current");
    });
  }

  if (!("IntersectionObserver" in window) || !headings.length) return;
  var visible = {};
  var io = new IntersectionObserver(
    function (entries) {
      entries.forEach(function (en) {
        visible[en.target.id] = en.isIntersecting;
      });
      // First heading in document order that is in the reading band wins;
      // otherwise keep the last heading scrolled past.
      for (var i = 0; i < headings.length; i++) {
        if (visible[headings[i].id]) return setActive(headings[i].id);
      }
      var current = null;
      for (var j = 0; j < headings.length; j++) {
        if (headings[j].getBoundingClientRect().top < 120) current = headings[j].id;
      }
      if (current) setActive(current);
    },
    { rootMargin: "-80px 0px -60% 0px", threshold: 0 }
  );
  headings.forEach(function (h) {
    io.observe(h);
  });
})();
