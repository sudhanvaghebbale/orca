// Small enhancements; every page still works without this script.
//  1. Photo uploads: shrink photos in the browser, keep their EXIF, show progress.
//  2. A lightbox for photos on the post page.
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
      const img = document.createElement('img');
      img.src = tile.dataset.url;
      img.alt = '';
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

  // --- Saving: shrink the photos, send everything with progress, then go to the memory ---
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
      if (xhr.status === 200 && body.redirect) location.assign(body.redirect);
      else fail(body.error || `Upload failed (${xhr.status}).`);
    };
    xhr.onerror = () => fail("Couldn't reach the server.");
    xhr.send(data);
  });

  // --- Pickers that apply as soon as they change (the archive's month list) ---
  document.addEventListener('change', (event) => {
    const select = event.target;
    if (select instanceof HTMLSelectElement && select.hasAttribute('data-autosubmit') && select.form) select.form.requestSubmit();
  });

  // --- Carousels: keep the dots and the "2/5" count in step with the swipe ---
  document.querySelectorAll('.carousel').forEach((carousel) => {
    const post = carousel.closest('.post, .memory');
    if (!post) return;
    const dots = [...post.querySelectorAll('.dots i')];
    const count = post.querySelector('.count');
    if (!dots.length && !count) return;
    const total = carousel.children.length;
    carousel.addEventListener('scroll', () => {
      const i = Math.round(carousel.scrollLeft / carousel.clientWidth);
      dots.forEach((dot, n) => dot.classList.toggle('on', n === i));
      if (count) count.textContent = `${i + 1}/${total}`;
    }, { passive: true });
  });

  // --- Back link: return to where you came from (a tag page, a search) when that was this site ---
  document.addEventListener('click', (event) => {
    const link = event.target.closest('a[data-back]');
    if (!link || event.metaKey || event.ctrlKey || event.shiftKey) return;
    try {
      if (history.length > 1 && new URL(document.referrer).origin === location.origin) {
        event.preventDefault();
        history.back();
      }
    } catch { /* no referrer: follow the link */ }
  });

  // --- Photo viewer ---
  const dialog = document.getElementById('lightbox');
  if (dialog) {
    const links = [...document.querySelectorAll('a[data-lightbox]')];
    const img = dialog.querySelector('img');
    const counter = dialog.querySelector('[data-lb-count]');
    let index = 0;

    const show = (i) => {
      index = (i + links.length) % links.length;
      img.src = links[index].href;
      counter.textContent = `${index + 1} / ${links.length}`;
    };

    dialog.classList.toggle('single', links.length < 2);
    links.forEach((link, i) => link.addEventListener('click', (e) => {
      e.preventDefault();
      show(i);
      dialog.showModal();
    }));

    dialog.addEventListener('click', (e) => {
      const action = e.target.closest('[data-lb]')?.dataset.lb;
      if (action === 'prev') show(index - 1);
      else if (action === 'next') show(index + 1);
      else if (action === 'close' || e.target === dialog || e.target === img) dialog.close();
    });
    dialog.addEventListener('keydown', (e) => {
      if (e.key === 'ArrowLeft') show(index - 1);
      if (e.key === 'ArrowRight') show(index + 1);
    });
    dialog.addEventListener('close', () => img.removeAttribute('src'));

    let startX = null;
    dialog.addEventListener('touchstart', (e) => { startX = e.touches[0].clientX; }, { passive: true });
    dialog.addEventListener('touchend', (e) => {
      if (startX === null) return;
      const dx = e.changedTouches[0].clientX - startX;
      startX = null;
      if (Math.abs(dx) > 50 && links.length > 1) show(index + (dx < 0 ? 1 : -1));
    });
  }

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
