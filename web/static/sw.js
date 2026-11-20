// Orca's service worker. It makes the app installable and fast, without ever caching pages:
//  - /static/ files: cached (versioned URLs forever, others network-first), so the shell loads fast.
//  - photo thumbnails and full-size images: cached on first view, newest 400 kept.
//  - navigations: always network; if offline, show a small offline page.
// HTML is never cached, so nothing readable is left behind in the cache after you log out. The
// photo cache is emptied on logout (see app.js).
'use strict';

const SHELL = 'orca-shell-v1';
const PHOTOS = 'orca-photos';
const MAX_PHOTOS = 400;
const PRECACHE = ['/static/offline.html', '/static/styles.css', '/static/icons/icon-192.png'];

self.addEventListener('install', (event) => {
  event.waitUntil(caches.open(SHELL).then((cache) => cache.addAll(PRECACHE)).then(() => self.skipWaiting()));
});

self.addEventListener('activate', (event) => {
  event.waitUntil(
    caches.keys()
      .then((keys) => Promise.all(keys.filter((k) => k.startsWith('orca-shell-') && k !== SHELL).map((k) => caches.delete(k))))
      .then(() => self.clients.claim()),
  );
});

self.addEventListener('fetch', (event) => {
  const request = event.request;
  if (request.method !== 'GET' || request.headers.has('range')) return;
  const url = new URL(request.url);
  if (url.origin !== self.location.origin) return;

  if (url.pathname.startsWith('/static/')) {
    // Pages reference their assets as ?v=<content hash>, so a versioned URL never changes, and
    // font files never change at all. Everything else is checked against the network first.
    const fixed = url.searchParams.has('v') || url.pathname.startsWith('/static/fonts/');
    event.respondWith(fixed ? cacheFirst(request) : networkFirst(request));
  } else if (/^\/photos\/\d+\/(thumb|full)$/.test(url.pathname)) {
    event.respondWith(cachedPhoto(request));
  } else if (request.mode === 'navigate') {
    event.respondWith(fetch(request).catch(() => caches.match('/static/offline.html')));
  }
});

async function cacheFirst(request) {
  const cache = await caches.open(SHELL);
  const hit = await cache.match(request);
  if (hit) return hit;
  const response = await fetch(request);
  if (response.ok) cache.put(request, response.clone());
  return response;
}

async function networkFirst(request) {
  const cache = await caches.open(SHELL);
  try {
    const response = await fetch(request);
    if (response.ok) cache.put(request, response.clone());
    return response;
  } catch (err) {
    const hit = await cache.match(request);
    if (hit) return hit;
    throw err;
  }
}

// Photo URLs carry ?v=<file name> and their content never changes, so a cached copy is always right.
async function cachedPhoto(request) {
  const cache = await caches.open(PHOTOS);
  const hit = await cache.match(request);
  if (hit) return hit;
  const response = await fetch(request);
  // A session that has expired answers with a redirect to the login page (HTML): never keep that.
  const isImage = (response.headers.get('Content-Type') || '').startsWith('image/');
  if (response.ok && !response.redirected && isImage) {
    cache.put(request, response.clone()).then(() => trim(cache));
  }
  return response;
}

// Entries come back oldest first, so dropping from the front evicts the oldest photos.
async function trim(cache) {
  const keys = await cache.keys();
  await Promise.all(keys.slice(0, Math.max(0, keys.length - MAX_PHOTOS)).map((k) => cache.delete(k)));
}
