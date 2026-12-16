extension RichEditor {
  // The editable body is serialized verbatim. Keep all handles outside it.
  static var imageResizeScript: String { #"""
    (() => {
      const body = document.body;
      const frame = document.createElement('div');
      frame.setAttribute('aria-hidden', 'true');
      frame.style.cssText = 'position:fixed;pointer-events:none;z-index:2147483647;outline:2px solid var(--editor-accent);user-select:none';
      const badge = document.createElement('span');
      badge.style.cssText = 'position:absolute;left:8px;white-space:nowrap;color:white;background:#202632df;border-radius:4px;padding:3px 6px;font:12px -apple-system';
      frame.append(badge);
      let image = null, drag = null;

      function position() {
        if (!image?.isConnected) return clear();
        const r = image.getBoundingClientRect();
        Object.assign(frame.style, {left:r.left+'px', top:r.top+'px', width:r.width+'px', height:r.height+'px'});
        // Keep a grip accessible even when both ends of a tall image are off screen.
        const top = Math.max(0, -r.top), bottom = Math.min(r.height, innerHeight-r.top);
        for (const side of frame.querySelectorAll('[data-grip="w"],[data-grip="e"]')) {
          side.hidden = r.height < 48;
          side.style.top = (top+bottom)/2+'px';
        }
        badge.hidden = !drag;
        if (drag) {
          badge.style.top = top+8+'px';
          badge.textContent = Math.round(r.width)+' × '+Math.round(r.height);
        }
      }
      const observer = new ResizeObserver(position);
      function clear() {
        if (drag) restoreStyle();
        drag = image = null;
        observer.disconnect();
        window.removeEventListener('scroll', position, true);
        window.removeEventListener('resize', position);
        frame.remove();
      }
      function select(img) {
        image = img;
        document.documentElement.append(frame);
        observer.observe(img);
        observer.observe(body);
        window.addEventListener('scroll', position, true);
        window.addEventListener('resize', position);
        position();
      }
      function restoreStyle() {
        if (drag.style === null) image.removeAttribute('style');
        else image.setAttribute('style', drag.style);
      }
      function start(e, x, y) {
        if (e.button !== 0 || drag || !image) return;
        e.preventDefault();
        const r = image.getBoundingClientRect();
        const style = getComputedStyle(body);
        const limit = body.clientWidth - parseFloat(style.paddingLeft) - parseFloat(style.paddingRight);
        drag = {pointer:e.pointerId, x, y, startX:e.clientX, startY:e.clientY,
          width:r.width, ratio:r.width/r.height, limit:Math.floor(limit), style:image.getAttribute('style')};
        e.currentTarget.setPointerCapture(e.pointerId);
        position();
      }
      function move(e) {
        if (drag?.pointer !== e.pointerId) return;
        const dx = (e.clientX-drag.startX)*drag.x;
        const dy = (e.clientY-drag.startY)*drag.y*drag.ratio;
        const delta = Math.abs(dx) >= Math.abs(dy) ? dx : dy;
        const width = Math.min(drag.limit, Math.max(16, Math.round(drag.width+delta)));
        // ResizeObserver aligns the frame after layout, once per rendered frame.
        image.style.width = width+'px';
        image.style.height = 'auto';
      }
      function finish(e) {
        if (drag?.pointer !== e.pointerId) return;
        const width = Math.round(image.getBoundingClientRect().width);
        const changed = width !== Math.round(drag.width);
        restoreStyle();
        drag = null;
        if (!changed) return position();

        // Replace the selected node once through WebKit's edit history. This produces
        // one undo step and one draft update, regardless of the number of pointer moves.
        const original = image;
        const index = Array.prototype.indexOf.call(body.querySelectorAll('img'), original);
        const updated = original.cloneNode(false);
        updated.removeAttribute('height');
        updated.width = width;
        Object.assign(updated.style, {width:width+'px', maxWidth:'100%', height:'auto'});
        const range = document.createRange();
        range.selectNode(image);
        const sel = getSelection();
        sel.removeAllRanges();
        sel.addRange(range);
        clear();
        if (!document.execCommand('insertHTML', false, updated.outerHTML) && original.isConnected) {
          original.replaceWith(updated);
          body.dispatchEvent(new Event('input', {bubbles:true}));
        }
        const replacement = body.querySelectorAll('img')[index];
        if (replacement) select(replacement);
      }

      for (const [name,x,y] of [['nw',-1,-1],['ne',1,-1],['sw',-1,1],['se',1,1],['w',-1,0],['e',1,0]]) {
        const grip = document.createElement('span');
        grip.dataset.grip = name;
        grip.title = \#(Catalog.javascript("dragToResize"));
        grip.style.cssText = 'position:absolute;pointer-events:auto;touch-action:none;width:9px;height:9px;border:1.5px solid white;border-radius:3px;background:var(--editor-accent);box-shadow:0 0 2px #0006;transform:translate(-50%,-50%)';
        Object.assign(grip.style, {left:x>0?'100%':'0', top:y>0?'100%':'0',
          cursor:y===0?'ew-resize':x===y?'nwse-resize':'nesw-resize'});
        grip.addEventListener('pointerdown', e => start(e,x,y));
        grip.addEventListener('pointermove', move);
        grip.addEventListener('pointerup', finish);
        grip.addEventListener('pointercancel', clear);
        grip.addEventListener('lostpointercapture', e => { if (drag?.pointer === e.pointerId) clear(); });
        frame.append(grip);
      }
      body.addEventListener('pointerdown', e => {
        if (image) clear();
        const img = e.target;
        if (e.button !== 0 || img.localName !== 'img' || !img.naturalWidth || img.closest('a')) return;
        e.preventDefault();
        body.focus({preventScroll:true});
        const range = document.createRange();
        range.setStartAfter(img);
        range.collapse(true);
        getSelection().removeAllRanges();
        getSelection().addRange(range);
        select(img);
      });
      body.addEventListener('input', () => { if (image) clear(); });
      document.addEventListener('keydown', e => {
        if (!image) return;
        if (e.key === 'Escape') e.preventDefault();
        clear();
      });
      window.addEventListener('blur', clear);
    })();
    """# }
}
