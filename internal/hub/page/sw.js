"use strict";
// Keeps one page, for when the hub is off. Everything else comes from the hub.
// shortcut: a changed offline.html arrives only with a changed sw.js; raise the number in CACHE with it.

const CACHE = "actum-offline-1";
const FILES = ["offline.html"];

self.addEventListener("install", e => e.waitUntil(caches.open(CACHE).then(c => c.addAll(FILES)).then(() => self.skipWaiting())));
self.addEventListener("activate", e => e.waitUntil(clients.claim()));
self.addEventListener("fetch", e => {
  if (e.request.mode === "navigate") e.respondWith(fetch(e.request).catch(() => caches.match(FILES[0])));
});
