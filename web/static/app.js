// Small enhancements.
//  1. The dialog that memories and the new/edit form load into (htmx fetches them, this opens it).
//  2. Photo uploads: shrink photos in the browser, keep their EXIF, show progress.
//  3. The service worker (installable app, faster loads) and its logout housekeeping.
(() => {
  'use strict';

  const DISPLAY_EDGE = 2000; // keep in step with photos.DisplayEdge on the server
  const SMALL_ENOUGH = 1.5 * 1024 * 1024;

  // Drawing to a canvas drops EXIF, so pull the original's EXIF segment out and send it alongside.
  // The result is a minimal JPEG (SOI + APP1 + EOI) the server can read with its normal parser.
  async function exifPart(file) {
    try {
      const buf = new Uint8Array(await file.slice(0, 256 * 1024).arrayBuffer());
      if (buf[0] !== 0xff || buf[1] !== 0xd8) return new Blob([]);
      let i = 2;
      while (i + 8 < buf.length && buf[i] === 0xff) {
        const marker = buf[i + 1];
        if (marker === 0xda) break; // start of image data: no more metadata
        const len = (buf[i + 2] << 8) | buf[i + 3];
        const isExif = marker === 0xe1 && String.fromCharCode(buf[i + 4], buf[i + 5], buf[i + 6], buf[i + 7]) === 'Exif';
        if (isExif) {
          return new Blob([new Uint8Array([0xff, 0xd8]), buf.slice(i, i + 2 + len), new Uint8Array([0xff, 0xd9])], { type: 'image/jpeg' });
        }
        i += 2 + len;
      }
    } catch { /* fall through */ }
    return new Blob([]);
  }

  // Returns a JPEG no larger than DISPLAY_EDGE, or the original file if it can't be decoded here
  // (for example HEIC in some browsers) so the server gets a chance to.
  async function shrink(file) {
    try {
      const bitmap = await createImageBitmap(file, { imageOrientation: 'from-image' });
      const scale = Math.min(1, DISPLAY_EDGE / Math.max(bitmap.width, bitmap.height));
      if (scale === 1 && file.size < SMALL_ENOUGH) {
        bitmap.close();
        return file;
      }
      const canvas = document.createElement('canvas');
      canvas.width = Math.round(bitmap.width * scale);
      canvas.height = Math.round(bitmap.height * scale);
      canvas.getContext('2d').drawImage(bitmap, 0, 0, canvas.width, canvas.height);
      bitmap.close();
      const blob = await new Promise((resolve) => canvas.toBlob(resolve, 'image/jpeg', 0.8));
      return blob || file;
    } catch {
      return file;
    }
  }

  // --- Dialog ---
  const modal = document.getElementById('modal');
  const modalBody = document.getElementById('modal-body');

  if (modal) { // the sign-in page has none
    document.addEventListener('htmx:afterSwap', (event) => {
      if (event.detail.target === modalBody && !modal.open) modal.showModal();
    });
    modal.addEventListener('click', (event) => {
      if (event.target === modal || event.target.closest('[data-close]')) {
        event.preventDefault();
        modal.close();
      }
    });
    modal.addEventListener('close', () => { // forget the form, and any photos picked in it
      modalBody.replaceChildren();
      picked.length = 0;
    });
  }

  // --- Photo picker: choose photos, see them as previews, remove any before saving ---
  // The browser keeps one list per file input, and can't drop a single file from it, so the chosen
  // files are kept here and the input is emptied after each pick.
  const picked = [];

  function renderPicks(form) {
    const strip = form.querySelector('[data-thumbs]');
    strip.querySelectorAll('[data-pick]').forEach((tile) => { URL.revokeObjectURL(tile.dataset.url); tile.remove(); });
    const addTile = strip.querySelector('.add');
    picked.forEach((file, i) => {
      const tile = document.createElement('div');
      tile.className = 'thumb';
      tile.setAttribute('data-pick', '');
      tile.dataset.url = URL.createObjectURL(file);
      const isVideo = file.type.startsWith('video/') || /\.(mp4|m4v|mov|webm|mkv)$/i.test(file.name);
      const img = document.createElement(isVideo ? 'video' : 'img'); // a still from the video, if the browser can play it
      if (isVideo) { img.muted = true; img.preload = 'metadata'; img.src = tile.dataset.url + '#t=0.1'; }
      else { img.src = tile.dataset.url; img.alt = ''; }
      const remove = document.createElement('button');
      remove.type = 'button';
      remove.className = 'x';
      remove.setAttribute('aria-label', `Remove ${file.name}`);
      remove.innerHTML = '<svg class="ic" aria-hidden="true"><use href="#i-x"/></svg>';
      remove.addEventListener('click', () => { picked.splice(i, 1); renderPicks(form); });
      tile.append(img, remove);
      strip.insertBefore(tile, addTile);
    });
  }

  document.addEventListener('change', (event) => {
    const input = event.target;
    if (!(input instanceof HTMLInputElement) || input.type !== 'file' || input.name !== 'photo' || !input.form) return;
    picked.push(...input.files);
    input.value = '';
    renderPicks(input.form);
  });

  // --- Saving: shrink the photos, send everything with progress, then show the page again ---
  document.addEventListener('submit', async (event) => {
    const form = event.target;
    if (!(form instanceof HTMLFormElement) || !form.hasAttribute('data-upload')) return;
    if (!picked.length) return; // nothing to upload: let the browser submit normally
    event.preventDefault();

    const button = form.querySelector('button[type=submit]');
    const progress = form.querySelector('progress');
    const note = form.querySelector('[data-note]');
    const errorBox = form.querySelector('[data-error]');
    const label = button.textContent;
    const keepOriginals = form.hasAttribute('data-keep-originals');

    const fail = (message) => {
      errorBox.textContent = message;
      errorBox.hidden = false;
      progress.hidden = true;
      note.hidden = true;
      button.disabled = false;
      button.textContent = label;
    };

    button.disabled = true;
    button.textContent = 'Saving…';
    errorBox.hidden = true;
    note.hidden = false;
    const data = new FormData(form);
    data.delete('photo');

    const files = [...picked];
    for (const [n, file] of files.entries()) {
      note.textContent = `Preparing photo ${n + 1} of ${files.length}…`;
      const blob = keepOriginals ? file : await shrink(file);
      const name = blob === file ? file.name : file.name.replace(/\.[^.]+$/, '') + '.jpg';
      data.append('photo', blob, name);
      data.append('exif', await exifPart(file), 'exif.jpg');
    }

    note.textContent = 'Uploading…';
    const xhr = new XMLHttpRequest();
    xhr.open('POST', form.action);
    xhr.setRequestHeader('Accept', 'application/json');
    xhr.upload.onprogress = (e) => {
      if (!e.lengthComputable) return;
      progress.hidden = false;
      progress.value = (e.loaded / e.total) * 100;
      note.textContent = `Uploading ${Math.round(progress.value)}%`;
    };
    xhr.onload = () => {
      if (xhr.responseURL.endsWith('/login')) { // the session expired mid-upload
        location.assign('/login');
        return;
      }
      let body = {};
      try { body = JSON.parse(xhr.responseText); } catch { /* not JSON */ }
      if (xhr.status === 200 && body.redirect) {
        const to = new URL(body.redirect, location);
        if (to.pathname + to.search === location.pathname + location.search) { // same page: show the new memory
          location.hash = to.hash;
          location.reload();
        } else {
          location.assign(to);
        }
      } else fail(body.error || `Upload failed (${xhr.status}).`);
    };
    xhr.upload.onload = () => { note.textContent = 'Processing…'; }; // videos are converted on the server
    xhr.onerror = () => fail("Couldn't reach the server.");
    xhr.send(data);
  });

  // --- Photo carousel on feed cards: arrow buttons, and the "2 / 5" position badge ---
  document.addEventListener('click', (event) => {
    const button = event.target.closest('[data-slide]');
    if (!button) return;
    const strip = button.closest('.carousel').querySelector('.strip');
    const smooth = !matchMedia('(prefers-reduced-motion: reduce)').matches;
    strip.scrollBy({ left: Number(button.dataset.slide) * strip.clientWidth, behavior: smooth ? 'smooth' : 'auto' });
  });

  document.addEventListener('keydown', (event) => { // arrow keys while the strip has focus
    const strip = event.target.closest?.('.carousel .strip');
    if (!strip || event.target !== strip || (event.key !== 'ArrowLeft' && event.key !== 'ArrowRight')) return;
    event.preventDefault();
    strip.scrollBy({ left: (event.key === 'ArrowLeft' ? -1 : 1) * strip.clientWidth });
  });

  document.addEventListener('scroll', (event) => { // scroll events don't bubble, so listen in the capture phase
    const strip = event.target;
    if (!(strip instanceof Element) || !strip.matches('.carousel .strip')) return;
    const carousel = strip.parentElement;
    const last = strip.children.length - 1;
    const index = Math.min(last, Math.max(0, Math.round(strip.scrollLeft / strip.clientWidth)));
    const pos = carousel.querySelector('[data-pos]');
    if (pos) pos.textContent = index + 1;
    carousel.dataset.at = index === 0 ? 'start' : index === last ? 'end' : 'middle';
  }, { capture: true, passive: true });

  // --- Service worker ---
  if ('serviceWorker' in navigator) {
    window.addEventListener('load', () => navigator.serviceWorker.register('/sw.js').catch(() => {}));
  }

  // Leave nothing viewable behind on a shared device: forget the cached photos when logging out.
  document.addEventListener('submit', (event) => {
    const form = event.target;
    if (!(form instanceof HTMLFormElement) || form.getAttribute('action') !== '/logout' || !('caches' in window)) return;
    event.preventDefault();
    caches.delete('orca-photos').catch(() => {}).finally(() => form.submit());
  });
})();
