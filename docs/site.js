/* subkit site — shared behaviour: copy buttons, tab panels, doc TOC. */
(function () {
  "use strict";

  /* ── copy-to-clipboard ─────────────────────────────────────
     Any element with [data-copy] copies that string. Any .copy
     inside a .code copies the sibling <pre> text.               */
  function announce(btn, msg) {
    var original = btn.dataset.label || btn.textContent;
    btn.dataset.label = original;
    btn.textContent = msg;
    btn.dataset.done = "1";
    window.setTimeout(function () {
      btn.textContent = original;
      delete btn.dataset.done;
    }, 1400);
  }

  function textFor(btn) {
    if (btn.dataset.copy) return btn.dataset.copy;
    var block = btn.closest(".code");
    var pre = block && block.querySelector("pre");
    return pre ? pre.textContent.replace(/\n+$/, "") : "";
  }

  document.addEventListener("click", function (event) {
    var btn = event.target.closest(".copy, [data-copy]");
    if (!btn) return;
    var text = textFor(btn);
    if (!text) return;
    navigator.clipboard.writeText(text).then(
      function () { announce(btn, "Copied"); },
      function () { announce(btn, "Press ⌘C"); }
    );
  });

  /* ── tab panels ────────────────────────────────────────────
     <div role="tablist" data-tabs> with buttons carrying
     aria-controls pointing at panel ids.                       */
  document.querySelectorAll("[data-tabs]").forEach(function (list) {
    var tabs = Array.prototype.slice.call(list.querySelectorAll(".tab"));

    function select(tab) {
      tabs.forEach(function (other) {
        var on = other === tab;
        other.setAttribute("aria-selected", on ? "true" : "false");
        other.tabIndex = on ? 0 : -1;
        var panel = document.getElementById(other.getAttribute("aria-controls"));
        if (panel) panel.hidden = !on;
      });
    }

    list.addEventListener("click", function (event) {
      var tab = event.target.closest(".tab");
      if (tab) select(tab);
    });

    list.addEventListener("keydown", function (event) {
      var i = tabs.indexOf(document.activeElement);
      if (i < 0) return;
      var next = null;
      if (event.key === "ArrowRight") next = tabs[(i + 1) % tabs.length];
      if (event.key === "ArrowLeft") next = tabs[(i - 1 + tabs.length) % tabs.length];
      if (event.key === "Home") next = tabs[0];
      if (event.key === "End") next = tabs[tabs.length - 1];
      if (!next) return;
      event.preventDefault();
      select(next);
      next.focus();
    });
  });

  /* ── doc table of contents ─────────────────────────────────
     Highlights the heading currently in view.                  */
  var tocLinks = document.querySelectorAll(".toc a[href^='#']");
  if (tocLinks.length && "IntersectionObserver" in window) {
    var byId = {};
    var headings = [];
    tocLinks.forEach(function (link) {
      var target = document.getElementById(link.getAttribute("href").slice(1));
      if (!target) return;
      byId[target.id] = link;
      headings.push(target);
    });

    var seen = new Set();
    var observer = new IntersectionObserver(function (entries) {
      entries.forEach(function (entry) {
        if (entry.isIntersecting) seen.add(entry.target.id);
        else seen.delete(entry.target.id);
      });
      var current = headings.filter(function (h) { return seen.has(h.id); })[0];
      if (!current) return;
      tocLinks.forEach(function (link) { link.classList.remove("active"); });
      byId[current.id].classList.add("active");
    }, { rootMargin: "-88px 0px -65% 0px" });

    headings.forEach(function (h) { observer.observe(h); });
  }
})();
