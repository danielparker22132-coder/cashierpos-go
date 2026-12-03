(function () {
  var KEY = "cashierpos_cart";
  var LAST_ORDER_KEY = "cashierpos_last_order";
  var PENDING_RECEIPT_KEY = "cashierpos_pending_receipt";
  var FREE_DELIVERY_THRESHOLD = 20000;
  var STATUS_AR = {
    "0": "تم الإنشاء",
    "1": "تم التجهيز",
    "2": "تم التسليم للمندوب",
    "3": "خرج للتوصيل",
    "4": "تم التوصيل",
    "5": "تم الإرجاع",
    "6": "تم الإبلاغ عن التوصيل",
    "7": "تم عد النقدية",
    "8": "تمت مطابقة الفاتورة",
    "9": "مكتمل",
    "10": "ملغى"
  };

  function byId(id) { return document.getElementById(id); }
  // Lane M: reduced-motion users get no animation anywhere — the
  // slider never auto-advances, reveal shows everything at once,
  // and fly-to-cart skips the flight (the badge still updates).
  function prefersReducedMotion() {
    return !!(window.matchMedia && window.matchMedia("(prefers-reduced-motion: reduce)").matches);
  }
  var quickViewReturnFocus = null;
  function loadCart() {
    try {
      var raw = localStorage.getItem(KEY);
      if (!raw) { return []; }
      var arr = JSON.parse(raw);
      if (!Array.isArray(arr)) { return []; }
      return arr.filter(function (it) {
        return it && Number.isInteger(it.id) && it.id > 0 &&
          Number.isInteger(it.qty) && it.qty > 0;
      });
    } catch (e) { return []; }
  }
  function saveCart(cart) {
    try { localStorage.setItem(KEY, JSON.stringify(cart)); } catch (e) {}
    updateBadge();
  }
  function cartCount() {
    var cart = loadCart();
    // FB F-23: the badge must agree with the drawer/cart, which only
    // render known catalog ids — but only when a catalog is actually
    // loaded on the page. window.STORE_CATALOG is embedded on home /
    // cart / checkout (full on cart/checkout, shown-set on home); the
    // detail page embeds NO catalog, so catalogMap there is only a
    // one-product DOM fallback and must NOT filter the badge (it would
    // hide every other real cart line). No embedded catalog at all
    // (order/policy pages) counts everything, as before.
    var embedded = window.STORE_CATALOG;
    if (!embedded || embedded.length === 0) {
      return cart.reduce(function (n, it) { return n + it.qty; }, 0);
    }
    var catalog = catalogMap();
    return cart.reduce(function (n, it) { return catalog[it.id] ? n + it.qty : n; }, 0);
  }
  function updateBadge() {
    var badge = byId("cart-badge");
    if (!badge) { return; }
    var n = cartCount();
    badge.textContent = n;
    badge.hidden = n === 0;
  }
  function fmtEGP(cents) {
    return (cents / 100).toFixed(2) + " ج.م";
  }
  function fmtQty(milli) {
    return parseFloat((milli / 1000).toFixed(3)).toString();
  }
  function escapeHtml(s) {
    return String(s).replace(/&/g, "&amp;").replace(/</g, "&lt;").replace(/>/g, "&gt;").replace(/"/g, "&quot;");
  }
  // FB F-22: #store-error was dead UI — nothing ever unhid it. A
  // store JS failure during initialisation (or any later uncaught
  // script error on the page) now shows it, and the retry button is
  // (re)wired here so it works even if the failure happened before
  // the normal wiring below ran. Resource errors (failed images)
  // carry no message and are ignored.
  function showStoreError() {
    var panel = byId("store-error");
    if (!panel) { return; }
    panel.hidden = false;
    var retry = byId("store-retry");
    if (retry) { retry.onclick = function () { window.location.reload(); }; }
  }
  window.addEventListener("error", function (ev) {
    if (ev && (ev.message || ev.error)) { showStoreError(); }
  });
  function toast(msg, isErr) {
    var box = byId("store-toasts");
    if (!box) { return; }
    var el = document.createElement("div");
    el.className = "store-toast" + (isErr ? " err" : "");
    el.textContent = msg;
    box.appendChild(el);
    setTimeout(function () { if (el.parentNode) { el.parentNode.removeChild(el); } }, 3500);
  }
  function catalogMap() {
    var map = {};
    (window.STORE_CATALOG || []).forEach(function (p) {
      map[p.id] = {
        id: p.id, name: p.name, category: p.category || "", unit: p.unit || "قطعة",
        price: p.price, original: p.original, isOffer: !!p.is_offer,
        offerName: p.offer_name || "",
        imageUrl: p.image_url || p.imageUrl || "",
        stock: (typeof p.available === "number") ? p.available : ((typeof p.stock === "number") ? p.stock : ((typeof p.stock_qty === "number") ? p.stock_qty : null)),
        description: p.description || "", barcode: p.barcode || "",
        minQty: (typeof p.min_qty === "number" && p.min_qty > 0) ? p.min_qty : ((typeof p.min_quantity === "number" && p.min_quantity > 0) ? p.min_quantity : 1)
      };
    });
    Array.prototype.forEach.call(document.querySelectorAll(".store-card[data-product-id], .store-detail[data-product-id]"), function (card) {
      var id = parseInt(card.getAttribute("data-product-id"), 10);
      if (!id || map[id]) { return; }
      var d = card.dataset || {};
      var stockVal = d.stockQty ? parseInt(d.stockQty, 10) : null;
      // FB F-13: the detail div carries no data-stock-qty, and the
      // detail page embeds no STORE_CATALOG — the only stock source on
      // that page is the rendered stock line ("متوفر الآن (10 متوفرة)").
      // Parse it so the detail stepper / add-to-cart see the real cap.
      if (stockVal === null || isNaN(stockVal)) {
        stockVal = null;
        var stockLine = document.querySelector('.store-stock[data-product-id="' + id + '"] .store-stock-text');
        if (stockLine) {
          var sm = stockLine.textContent.match(/(\d+)\s*متوفرة/);
          if (sm) { stockVal = parseInt(sm[1], 10); }
        }
      }
      // FB F-13 (residual): the detail div carries no data-min-qty
      // either, so the fallback minQty would be 1 even when the
      // template rendered min="5" on #detail-qty. Read the input's
      // min (server-rendered, authoritative) for detail cards.
      var minVal = d.minQty ? Math.max(1, parseInt(d.minQty, 10) || 1) : 1;
      if (minVal === 1 && card.classList && card.classList.contains("store-detail")) {
        var dqInput = byId("detail-qty");
        if (dqInput && dqInput.min) { minVal = Math.max(1, parseInt(dqInput.min, 10) || 1); }
      }
      map[id] = {
        id: id, name: card.getAttribute("data-product-name") || "",
        category: card.getAttribute("data-product-category") || "",
        unit: card.getAttribute("data-product-unit") || "قطعة",
        price: parseInt(card.getAttribute("data-price-cents") || "0", 10),
        original: parseInt(card.getAttribute("data-original-cents") || "0", 10),
        isOffer: card.getAttribute("data-is-offer") === "true",
        offerName: "",
        imageUrl: d.imageUrl || "", stock: stockVal,
        description: d.description || "", barcode: d.barcode || "",
        minQty: minVal
      };
    });
    return map;
  }
  // IQ-L8: the w= rewrite applies to Unsplash hosts ONLY (like Go's
  // rewriteUnsplashWidth) — rewriting w= on any host could mangle a
  // bundled /static URL or another provider's sizing param.
  function imageUrlFor(p, width) {
    if (!p || !p.imageUrl) { return ""; }
    var u = p.imageUrl;
    if (width && /^https?:\/\/images\.unsplash\.com\//.test(u)) { u = u.replace(/w=\d+/, "w=" + width); }
    return u;
  }
  function enhanceCards() {
    var catalog = catalogMap();
    Array.prototype.forEach.call(document.querySelectorAll(".store-img[data-product-id]"), function (box) {
      var id = parseInt(box.getAttribute("data-product-id"), 10);
      if (box.tagName === "IMG" || box.querySelector("img")) { return; }
      var p = catalog[id];
      var src = imageUrlFor(p, 500);
      if (src) {
        box.innerHTML = "";
        var img = document.createElement("img");
        img.src = src;
        img.alt = p.name || "صورة منتج";
        img.loading = "lazy";
        box.appendChild(img);
      }
    });
    var hero = byId("hero-image");
    if (hero && !hero.querySelector("img")) {
      var heroSrc = "";
      var heroAlt = "صورة منتج من المتجر";
      // IQ-L8: iterate the catalog in SERVER order (the STORE_CATALOG
      // array, ListStoreProducts order) — Object.keys(catalog) is
      // ascending ProductID, which picks a different hero than Go's
      // ORDER BY ProductName. NOTE: this mirror is dead in practice —
      // SSR always renders an <img> when any product has an image —
      // but if it ever runs, it must agree with heroImageURL.
      var firstWithImage = null;
      var firstPhoneImage = null;
      var firstOfferImage = null;
      var firstPhoneOfferImage = null;
      (window.STORE_CATALOG || []).forEach(function (item) {
        var p = catalog[item.id];
        if (!p || !p.imageUrl) { return; }
        if (!firstWithImage) { firstWithImage = p; }
        if (p.category === "موبايلات") {
          if (!firstPhoneImage) { firstPhoneImage = p; }
          if (p.isOffer && !firstPhoneOfferImage) { firstPhoneOfferImage = p; }
        }
        if (p.isOffer && !firstOfferImage) { firstOfferImage = p; }
      });
      // Lane M (superset of lane B's rule, mirrors heroImageURL in
      // Go): موبايلات offer first, then any موبايلات, then any
      // offer, then the first product with an image.
      var heroPick = firstPhoneOfferImage || firstPhoneImage || firstOfferImage || firstWithImage;
      if (heroPick) { heroSrc = imageUrlFor(heroPick, 1200); heroAlt = heroPick.name; }
      if (heroSrc) {
        hero.innerHTML = "";
        var himg = document.createElement("img");
        himg.src = heroSrc;
        himg.alt = heroAlt;
        himg.fetchPriority = "high";
        hero.appendChild(himg);
      }
    }
    Array.prototype.forEach.call(document.querySelectorAll(".store-stock[data-product-id]"), function (line) {
      var id = parseInt(line.getAttribute("data-product-id"), 10);
      var p = catalog[id];
      if (!p || p.stock === null || p.stock === undefined) { return; }
      var text = line.querySelector(".store-stock-text");
      if (!text) { return; }
      line.classList.remove("in", "low", "out");
      if (p.stock <= 0) {
        line.classList.add("out");
        text.textContent = "نفذت الكمية";
        Array.prototype.forEach.call(document.querySelectorAll('[data-add-to-cart="' + id + '"]'), function (b) { b.disabled = true; });
      } else if (p.minQty > 1 && p.stock < p.minQty) {
        // E-L7: stock below the minimum order quantity can never be
        // ordered at any quantity — render it unavailable with a clear
        // reason instead of the contradictory "limited stock" line,
        // and disable Add (the server template renders the same state).
        line.classList.add("out");
        text.textContent = "غير متاح للطلب حالياً";
        Array.prototype.forEach.call(document.querySelectorAll('[data-add-to-cart="' + id + '"]'), function (b) { b.disabled = true; });
      } else if (p.stock <= 3) {
        line.classList.add("low");
        text.textContent = "كمية محدودة (" + p.stock + " متوفرة)";
      } else {
        line.classList.add("in");
        text.textContent = "متوفر الآن (" + p.stock + " متوفرة)";
      }
    });
    var detailImg = byId("product-image");
    var detail = document.querySelector(".store-detail[data-product-id]");
    if (detailImg && detail) {
      var pid = parseInt(detail.getAttribute("data-product-id"), 10);
      var pp = catalog[pid];
      var dsrc = imageUrlFor(pp, 600);
      if (dsrc) {
        detailImg.innerHTML = "";
        var dimg = document.createElement("img");
        dimg.src = dsrc;
        dimg.alt = pp.name || "صورة منتج";
        detailImg.appendChild(dimg);
      }
      if (pp && pp.barcode) {
        var bc = byId("product-barcode");
        if (bc) { bc.hidden = false; bc.textContent = "الباركود: " + pp.barcode; }
      }
      if (pp && pp.description) {
        var desc = byId("product-description");
        if (desc) { desc.textContent = pp.description; }
      }
      if (pp && pp.minQty > 1) {
        var q = byId("detail-qty");
        if (q) { q.min = pp.minQty; if (parseInt(q.value, 10) < pp.minQty) { q.value = pp.minQty; } }
      }
      // FB F-13: the template hardcodes max="1000" on #detail-qty and
      // the "+" handler clamps to that max, so the stepper ignored the
      // stock cap. The stock is now in the catalog (STORE_CATALOG on
      // home, parsed stock line on the detail page) — clamp max to it.
      // If minQty > stock the product can never be added: clamp the
      // value to stock, disable Add, and say so next to the stepper.
      if (pp && pp.stock !== null && pp.stock !== undefined) {
        var dq = byId("detail-qty");
        if (dq) {
          dq.max = pp.stock;
          var curVal = parseInt(dq.value, 10);
          if (pp.minQty > pp.stock) {
            dq.value = pp.stock;
            dq.min = pp.stock;
            var dAdd = document.querySelector('[data-add-to-cart="' + pid + '"]');
            if (dAdd) { dAdd.disabled = true; }
            if (!byId("detail-stock-limit")) {
              var dActions = document.querySelector(".store-detail .store-actions");
              if (dActions) {
                var dNote = document.createElement("p");
                dNote.id = "detail-stock-limit";
                dNote.className = "store-alert err";
                dNote.textContent = "الحد الأدنى للطلب (" + pp.minQty + ") أكبر من الكمية المتاحة (" + pp.stock + ") — لا يمكن إضافة هذا المنتج حالياً";
                dActions.parentNode.insertBefore(dNote, dActions.nextSibling);
              }
            }
          } else if (!isNaN(curVal) && curVal > pp.stock) { dq.value = pp.stock; }
        }
      }
    }
  }
  function flyToCart(sourceEl, imgUrl) {
    var target = byId("cart-open-btn");
    if (!target || !sourceEl) { return; }
    var badge0 = byId("cart-badge");
    // Lane M: reduced motion skips the flight entirely (the badge
    // bump below still runs; its animation is killed by the
    // prefers-reduced-motion CSS rule, so the count just updates).
    // The 600ms flight below must stay in sync with the .store-fly
    // transition (600ms) in store.css.
    if (prefersReducedMotion()) {
      if (badge0) {
        badge0.classList.remove("bump");
        void badge0.offsetWidth;
        badge0.classList.add("bump");
      }
      return;
    }
    var r = sourceEl.getBoundingClientRect();
    var t = target.getBoundingClientRect();
    var fly = document.createElement("div");
    fly.className = "store-fly";
    fly.style.left = r.left + "px";
    fly.style.top = r.top + "px";
    fly.style.width = Math.min(120, r.width) + "px";
    fly.style.height = Math.min(120, r.height) + "px";
    if (imgUrl) {
      var im = document.createElement("img");
      im.src = imgUrl;
      im.alt = "";
      fly.appendChild(im);
    }
    document.body.appendChild(fly);
    requestAnimationFrame(function () {
      fly.style.left = t.left + "px";
      fly.style.top = t.top + "px";
      fly.style.width = "24px";
      fly.style.height = "24px";
      fly.style.opacity = "0.4";
    });
    setTimeout(function () { if (fly.parentNode) { fly.parentNode.removeChild(fly); } }, 600);
    var badge = byId("cart-badge");
    if (badge) {
      badge.classList.remove("bump");
      void badge.offsetWidth;
      badge.classList.add("bump");
    }
  }
  function addToCart(id, qty, btn) {
    var catalog = catalogMap();
    var p = catalog[id];
    if (!p) { return; }
    var minQty = p.minQty || 1;
    if (qty < minQty) { qty = minQty; }
    if (p.stock !== null && p.stock !== undefined) {
      var cart = loadCart();
      var existing = 0;
      cart.forEach(function (it) { if (it.id === id) { existing = it.qty; } });
      if (existing + qty > p.stock) {
        if (p.stock <= 0) { toast("نفذت الكمية", true); return; }
        toast("لقد وصلت للحد الأقصى للكمية المتاحة بالمخزن", true);
        qty = p.stock - existing;
        if (qty < minQty) { return; }
      }
    }
    var c2 = loadCart();
    var found = false;
    c2.forEach(function (it) {
      if (it.id === id) { it.qty = Math.min(it.qty + qty, 100000); found = true; }
    });
    if (!found) { c2.push({ id: id, qty: qty }); }
    saveCart(c2);
    renderDrawer();
    renderCart();
    renderCheckoutSummary();
    toast(p.name + " أضيف إلى العربة");
    if (btn) {
      var card = btn.closest ? btn.closest(".store-card") : null;
      var imgEl = card ? card.querySelector(".store-img img") : null;
      flyToCart(btn, imgEl ? imgEl.src : imageUrlFor(p, 500));
      var old = btn.textContent;
      btn.textContent = "تمت الإضافة";
      btn.disabled = true;
      setTimeout(function () { btn.textContent = old; btn.disabled = false; }, 1200);
    }
  }
  document.addEventListener("click", function (ev) {
    var btn = ev.target && ev.target.closest ? ev.target.closest("[data-add-to-cart]") : null;
    if (!btn || btn.disabled) { return; }
    var id = parseInt(btn.getAttribute("data-add-to-cart"), 10);
    if (!id || id <= 0) { return; }
    var qty = 1;
    var qtyInputId = btn.getAttribute("data-add-to-cart-qty");
    if (qtyInputId) {
      var input = byId(qtyInputId);
      if (input) {
        var v = parseInt(input.value, 10);
        if (Number.isInteger(v) && v > 0 && v <= 1000) { qty = v; }
      }
    }
    addToCart(id, qty, btn);
  });
  function drawerTotals() {
    var cart = loadCart();
    var catalog = catalogMap();
    var subtotal = 0;
    cart.forEach(function (it) {
      var p = catalog[it.id];
      if (p) { subtotal += p.price * it.qty; }
    });
    return { subtotal: subtotal };
  }
  function renderDrawer() {
    var body = byId("cart-drawer-body");
    var foot = byId("cart-drawer-footer");
    if (!body || !foot) { return; }
    var cart = loadCart();
    var catalog = catalogMap();
    var known = cart.filter(function (it) { return catalog[it.id]; });
    if (known.length === 0) {
      body.innerHTML = '<p class="store-empty">عربة التسوق فارغة</p>';
      foot.innerHTML = "";
      return;
    }
    var total = 0;
    var rows = known.map(function (it) {
      var p = catalog[it.id];
      var line = p.price * it.qty;
      total += line;
      var thumb = imageUrlFor(p, 200);
      var thumbHtml = thumb ? '<img src="' + escapeHtml(thumb) + '" alt="">' : "لا توجد صورة";
      return '<div class="store-line"><div class="store-line-thumb">' + thumbHtml + '</div>' +
        '<div class="store-line-info"><div class="store-line-name">' + escapeHtml(p.name) + '</div>' +
        '<div class="store-line-price num">' + fmtEGP(p.price) + '</div>' +
        '<span class="store-stepper"><button type="button" data-cart-dec="' + p.id + '" aria-label="تقليل الكمية">−</button>' +
        '<span class="num">' + it.qty + '</span>' +
        '<button type="button" data-cart-inc="' + p.id + '" aria-label="زيادة الكمية">+</button></span> ' +
        '<button type="button" class="store-line-del" data-cart-remove="' + p.id + '">حذف</button></div>' +
        '<div class="num">' + fmtEGP(line) + '</div></div>';
    }).join("");
    body.innerHTML = rows;
    var fee = (typeof window.STORE_ZONE_FEE === "number") ? window.STORE_ZONE_FEE : null;
    var progress = "";
    if (fee !== null && fee > 0) {
      if (total >= FREE_DELIVERY_THRESHOLD) {
        progress = '<p class="store-progress-text">طلبك مؤهل للشحن المجاني</p><div class="store-progress"><span style="width:100%"></span></div>';
      } else {
        var remain = FREE_DELIVERY_THRESHOLD - total;
        var pct = Math.round(total / FREE_DELIVERY_THRESHOLD * 100);
        progress = '<p class="store-progress-text">أضف بـ ' + fmtEGP(remain) + ' إضافية للحصول على توصيل مجاني</p><div class="store-progress"><span style="width:' + pct + '%"></span></div>';
      }
    }
    var feeText = fee === null ? "حسب المنطقة" : (fee === 0 ? "مجاني" : fmtEGP(fee));
    var grand = fee === null ? total : total + fee;
    foot.innerHTML = progress +
      '<div class="store-totals"><div class="row"><span>المجموع الفرعي</span><span class="num">' + fmtEGP(total) + '</span></div>' +
      '<div class="row"><span>رسوم التوصيل</span><span>' + feeText + '</span></div>' +
      '<div class="row grand"><span>الإجمالي الكلي</span><span class="num">' + fmtEGP(grand) + '</span></div></div>' +
      '<a class="store-btn store-btn-primary store-btn-block" href="/checkout">متابعة الشراء وإتمام الطلب</a>';
  }
  function openDrawer() {
    renderDrawer();
    var root = byId("store-drawer-root");
    if (root) { root.hidden = false; }
    document.body.style.overflow = "hidden";
  }
  function closeDrawer() {
    var root = byId("store-drawer-root");
    if (root) { root.hidden = true; }
    document.body.style.overflow = "";
  }
  var cartOpenBtn = byId("cart-open-btn");
  if (cartOpenBtn) { cartOpenBtn.addEventListener("click", openDrawer); }
  var cartCloseBtn = byId("cart-close-btn");
  if (cartCloseBtn) { cartCloseBtn.addEventListener("click", closeDrawer); }
  var cartOverlay = byId("cart-overlay");
  if (cartOverlay) { cartOverlay.addEventListener("click", closeDrawer); }
  function openQuickView(id) {
    var catalog = catalogMap();
    var p = catalog[id];
    var modal = byId("quick-view-modal");
    var body = byId("quick-view-body");
    if (!p || !modal || !body) { return; }
    // Lane M: remember where focus was so closing returns to it.
    quickViewReturnFocus = document.activeElement;
    var src = imageUrlFor(p, 600);
    var imgHtml = src ? '<img src="' + escapeHtml(src) + '" alt="' + escapeHtml(p.name) + '">' : "لا توجد صورة";
    var minQty = p.minQty || 1;
    var stockHtml = '<p class="store-stock in"><span class="dot"></span><span class="store-stock-text">متوفر الآن</span></p>';
    if (p.stock !== null && p.stock !== undefined) {
      if (p.stock <= 0) { stockHtml = '<p class="store-stock out"><span class="dot"></span><span class="store-stock-text">نفذت الكمية</span></p>'; }
      // E-L7: stock below the minimum order quantity can never be
      // ordered — show it unavailable with the reason, like the grid.
      else if (minQty > 1 && p.stock < minQty) { stockHtml = '<p class="store-stock out"><span class="dot"></span><span class="store-stock-text">غير متاح للطلب حالياً — الكمية المتوفرة أقل من الحد الأدنى للطلب</span></p>'; }
      else if (p.stock <= 3) { stockHtml = '<p class="store-stock low"><span class="dot"></span><span class="store-stock-text">كمية محدودة (' + p.stock + ' متوفرة)</span></p>'; }
      else { stockHtml = '<p class="store-stock in"><span class="dot"></span><span class="store-stock-text">متوفر الآن (' + p.stock + ' متوفرة)</span></p>'; }
    }
    var maxAttr = (p.stock !== null && p.stock !== undefined) ? ' max="' + p.stock + '"' : ' max="1000"';
    // FB F-10: the out-of-stock state shows «نفذت الكمية» but the Add
    // button was still enabled — disable it, as the grid/detail
    // templates do for stock 0. E-L7: same for stock below the minimum.
    var qvAddDisabled = (p.stock !== null && p.stock !== undefined && (p.stock <= 0 || (minQty > 1 && p.stock < minQty))) ? " disabled" : "";
    // E-L8: an offer shows the struck-through original price + the promo
    // badge, exactly like the home card (store-old-price / store-offer).
    // IQ-L7: the badge shows the live offer NAME (from the catalog
    // JSON), falling back to "عرض خاص" only when the name is empty —
    // the same label the card/detail show for the same offer.
    var priceHtml = '<p>' + ((p.isOffer && p.original > p.price) ? '<span class="store-old-price num">' + fmtEGP(p.original) + '</span> ' : '') + '<span class="store-price num">' + fmtEGP(p.price) + '</span></p>' +
      ((p.isOffer && p.original > p.price) ? '<p><span class="store-offer">' + escapeHtml(p.offerName || "عرض خاص") + '</span></p>' : '');
    body.innerHTML =
      '<div class="store-detail-img">' + imgHtml + '</div>' +
      '<h3>' + escapeHtml(p.name) + '</h3>' +
      (p.category ? '<p class="store-cat">' + escapeHtml(p.category) + '</p>' : "") +
      (p.barcode ? '<p class="store-barcode">الباركود: <span class="num" dir="ltr">' + escapeHtml(p.barcode) + '</span></p>' : "") +
      '<p class="store-desc">' + escapeHtml(p.description || "لا يوجد وصف متاح لهذا المنتج.") + '</p>' +
      priceHtml +
      stockHtml +
      '<p class="store-unit">' + escapeHtml(p.unit) + '</p>' +
      '<div class="store-actions"><span class="store-stepper">' +
      '<button type="button" id="qv-dec" aria-label="تقليل الكمية">−</button>' +
      '<input id="qv-qty" class="qty-input" type="number" min="' + minQty + '"' + maxAttr + ' step="1" value="' + minQty + '" aria-label="الكمية">' +
      '<button type="button" id="qv-inc" aria-label="زيادة الكمية">+</button></span>' +
      '<button type="button" class="store-btn store-btn-primary" data-add-to-cart="' + p.id + '" data-add-to-cart-qty="qv-qty"' + qvAddDisabled + '>أضف للسلة</button></div>';
    modal.hidden = false;
    document.body.style.overflow = "hidden";
    // Lane M: move focus into the dialog (close button first).
    var qvCloseBtn = byId("quick-view-close");
    if (qvCloseBtn) { qvCloseBtn.focus(); }
    var qvQty = byId("qv-qty");
    var dec = byId("qv-dec");
    var inc = byId("qv-inc");
    // E-L7: when stock is below the minimum the stepper's min (5) would
    // sit above its max (3) — clamp the value/min to stock, mirroring
    // the detail page. Add stays disabled, so nothing can be ordered.
    if (qvQty && p.stock !== null && p.stock !== undefined && minQty > 1 && p.stock < minQty) {
      qvQty.value = p.stock;
      qvQty.min = p.stock;
    }
    if (dec && qvQty) { dec.addEventListener("click", function () { var v = parseInt(qvQty.value, 10) || parseInt(qvQty.min, 10) || 1; qvQty.value = Math.max(parseInt(qvQty.min, 10) || 1, v - 1); }); }
    if (inc && qvQty) { inc.addEventListener("click", function () { var v = parseInt(qvQty.value, 10) || minQty; var mx = parseInt(qvQty.max, 10) || 1000; qvQty.value = Math.min(mx, v + 1); }); }
  }
  function closeQuickView() {
    var modal = byId("quick-view-modal");
    if (modal) { modal.hidden = true; }
    document.body.style.overflow = "";
    // Lane M: return focus to whatever opened the dialog.
    if (quickViewReturnFocus && document.contains(quickViewReturnFocus)) {
      quickViewReturnFocus.focus();
      quickViewReturnFocus = null;
    }
  }
  var qvClose = byId("quick-view-close");
  if (qvClose) { qvClose.addEventListener("click", closeQuickView); }
  var qvModal = byId("quick-view-modal");
  if (qvModal) { qvModal.addEventListener("click", function (ev) { if (ev.target === qvModal) { closeQuickView(); } }); }
  document.addEventListener("click", function (ev) {
    var t = ev.target && ev.target.closest ? ev.target.closest("[data-quick-view]") : null;
    var id = 0;
    if (t) {
      id = parseInt(t.getAttribute("data-quick-view"), 10);
    } else if (ev.target && ev.target.closest) {
      // FB F-19: the card body opens quick-view too (D3: "card click
      // opens it"), not just the image. The a/button/input guard below
      // still protects the name link, the Details link and Add.
      var card = ev.target.closest(".store-card");
      if (card) { id = parseInt(card.getAttribute("data-product-id"), 10); }
    }
    if (!id || id <= 0) { return; }
    if (ev.target && ev.target.closest && ev.target.closest("a,button,input,select,textarea")) { return; }
    openQuickView(id);
  });
  document.addEventListener("keydown", function (ev) {
    if (ev.key === "Escape") { closeQuickView(); closeDrawer(); }
    // Lane M: keep Tab inside the open quick-view dialog (focus trap).
    if (ev.key === "Tab") {
      var qvm = byId("quick-view-modal");
      if (qvm && !qvm.hidden) {
        var items = qvm.querySelectorAll('button, input, select, textarea, a[href], [tabindex]:not([tabindex="-1"])');
        if (items.length > 0) {
          var first = items[0];
          var last = items[items.length - 1];
          if (ev.shiftKey && document.activeElement === first) { ev.preventDefault(); last.focus(); }
          else if (!ev.shiftKey && document.activeElement === last) { ev.preventDefault(); first.focus(); }
        }
      }
    }
    // FB F-18: the quick-view image is focusable (tabindex=0,
    // role=button) — Enter/Space must activate it like a click.
    if (ev.key === "Enter" || ev.key === " ") {
      var qv = ev.target && ev.target.closest ? ev.target.closest("[data-quick-view]") : null;
      if (qv) {
        ev.preventDefault();
        var qid = parseInt(qv.getAttribute("data-quick-view"), 10);
        if (qid > 0) { openQuickView(qid); }
      }
    }
  });
  document.addEventListener("click", function (ev) {
    var t = ev.target && ev.target.closest ? ev.target.closest("[data-cart-inc],[data-cart-dec],[data-cart-remove]") : null;
    if (!t) { return; }
    var id = parseInt(t.getAttribute("data-cart-inc") || t.getAttribute("data-cart-dec") || t.getAttribute("data-cart-remove"), 10);
    var cart = loadCart();
    var catalog = catalogMap();
    var p = catalog[id];
    if (t.hasAttribute("data-cart-remove")) {
      cart = cart.filter(function (it) { return it.id !== id; });
      if (p) { toast("تم حذف " + p.name + " من السلة"); }
    } else {
      cart.forEach(function (it) {
        if (it.id !== id) { return; }
        if (t.hasAttribute("data-cart-inc")) {
          var mx = (p && p.stock !== null && p.stock !== undefined) ? p.stock : 100000;
          if (it.qty + 1 > mx) { toast("لقد وصلت للحد الأقصى للكمية المتاحة بالمخزن", true); return; }
          it.qty = Math.min(it.qty + 1, 100000);
        }
        if (t.hasAttribute("data-cart-dec")) {
          // FB F-17: floor the decrement at the product's minQty —
          // the line must never walk below the displayed minimum
          // (removal stays on the dedicated delete button).
          var mn = (p && p.minQty) ? p.minQty : 1;
          if (it.qty <= mn) { toast("الحد الأدنى للطلب: " + mn, true); return; }
          it.qty = it.qty - 1;
        }
      });
      cart = cart.filter(function (it) { return it.qty > 0; });
    }
    saveCart(cart);
    renderCart();
    renderDrawer();
    renderCheckoutSummary();
  });
  function renderCart() {
    var root = byId("cart-root");
    if (!root) { return; }
    var cart = loadCart();
    var catalog = catalogMap();
    var checkoutBtn = byId("cart-checkout-btn");
    var known = cart.filter(function (it) { return catalog[it.id]; });
    if (known.length === 0) {
      root.innerHTML = '<p class="store-empty">عربة التسوق فارغة</p>';
      if (checkoutBtn) { checkoutBtn.style.display = "none"; }
      var totals = byId("cart-totals");
      if (totals) { totals.hidden = true; }
      var prog = byId("cart-progress");
      if (prog) { prog.hidden = true; }
      return;
    }
    if (checkoutBtn) { checkoutBtn.style.display = ""; }
    var total = 0;
    var rows = known.map(function (it) {
      var p = catalog[it.id];
      var line = p.price * it.qty;
      total += line;
      var thumb = imageUrlFor(p, 200);
      var thumbHtml = thumb ? '<img src="' + escapeHtml(thumb) + '" alt="" style="width:48px;height:48px;object-fit:cover;border-radius:8px;vertical-align:middle;margin-inline-end:8px">' : "";
      return '<tr><td>' + thumbHtml + '<a href="/store/product/' + p.id + '">' + escapeHtml(p.name) + "</a></td>" +
        '<td><button type="button" class="store-btn store-btn-small" data-cart-dec="' + p.id + '">−</button> ' +
        '<span class="num">' + it.qty + "</span> " +
        '<button type="button" class="store-btn store-btn-small" data-cart-inc="' + p.id + '">+</button></td>' +
        '<td class="num col-unit">' + fmtEGP(p.price) + "</td>" +
        '<td class="num">' + fmtEGP(line) + "</td>" +
        '<td><button type="button" class="store-btn store-btn-small" data-cart-remove="' + p.id + '">حذف</button></td></tr>';
    }).join("");
    root.innerHTML = '<div class="store-table-wrap store-cart-wrap"><table><thead><tr><th>المنتج</th><th>الكمية</th><th class="col-unit">سعر الوحدة</th><th>الإجمالي</th><th></th></tr></thead>' +
      "<tbody>" + rows + "</tbody></table></div>";
    var fee = (typeof window.STORE_ZONE_FEE === "number") ? window.STORE_ZONE_FEE : null;
    var totalsEl = byId("cart-totals");
    if (totalsEl) {
      totalsEl.hidden = false;
      var sub = byId("cart-subtotal");
      if (sub) { sub.textContent = fmtEGP(total); }
      var feeEl = byId("cart-fee");
      if (feeEl) { feeEl.textContent = fee === null ? "حسب المنطقة" : (fee === 0 ? "مجاني" : fmtEGP(fee)); }
      var grandEl = byId("cart-grand");
      if (grandEl) { grandEl.textContent = fmtEGP(fee === null ? total : total + fee); }
    }
    var progEl = byId("cart-progress");
    if (progEl) {
      if (fee !== null && fee > 0) {
        progEl.hidden = false;
        var bar = byId("cart-progress-bar");
        var ptext = byId("cart-progress-text");
        if (total >= FREE_DELIVERY_THRESHOLD) {
          if (bar) { bar.style.width = "100%"; }
          if (ptext) { ptext.textContent = "طلبك مؤهل للشحن المجاني"; }
        } else {
          var remain = FREE_DELIVERY_THRESHOLD - total;
          if (bar) { bar.style.width = Math.round(total / FREE_DELIVERY_THRESHOLD * 100) + "%"; }
          if (ptext) { ptext.textContent = "أضف بـ " + fmtEGP(remain) + " إضافية للحصول على توصيل مجاني"; }
        }
      } else { progEl.hidden = true; }
    }
  }
  function renderCheckoutPreview(box, res) {
    var rows = res.lines.map(function (ln) {
      var free = "";
      if (ln.free_qty > 0) {
        free = '<br><span class="store-offer">+' + fmtQty(ln.free_qty) + " مجاناً" +
          (ln.free_offer ? " — " + escapeHtml(ln.free_offer) : "") + "</span>";
      }
      var saved = ln.line_saved > 0 ?
        '<br><span class="store-cat">خصم ' + fmtEGP(ln.line_saved) + "</span>" : "";
      return "<tr><td>" + escapeHtml(ln.name) + free + '</td><td class="num">' + fmtQty(ln.qty) +
        '</td><td class="num">' + fmtEGP(ln.unit_price) + '</td><td class="num">' + fmtEGP(ln.line_net) + saved + "</td></tr>";
    }).join("");
    var promoSaved = res.line_saved_total + res.invoice_saved;
    var totals = '<div class="store-totals">' +
      '<div class="row"><span>المجموع الفرعي</span><span class="num">' + fmtEGP(res.items_gross) + "</span></div>";
    if (promoSaved > 0) {
      totals += '<div class="row"><span>خصم العروض' + (res.invoice_offer ? " — " + escapeHtml(res.invoice_offer) : "") + '</span><span class="num">− ' + fmtEGP(promoSaved) + "</span></div>";
    }
    if (res.zone_fee === null || res.zone_fee === undefined) {
      totals += '<div class="row"><span>رسوم التوصيل</span><span>اختر المنطقة لعرض الرسوم</span></div>' +
        '<div class="row grand"><span>الإجمالي الكلي</span><span>يُحسب بعد اختيار المنطقة</span></div>';
      window.STORE_ZONE_FEE = null;
      window.STORE_GRAND_TOTAL_CENTS = null;
    } else {
      window.STORE_ZONE_FEE = res.zone_fee;
      window.STORE_GRAND_TOTAL_CENTS = res.grand_total;
      totals += '<div class="row"><span>رسوم التوصيل (' + escapeHtml(res.zone) + ')</span><span class="num">' + (res.zone_fee === 0 ? "مجاني" : fmtEGP(res.zone_fee)) + "</span></div>" +
        '<div class="row grand"><span>الإجمالي الكلي</span><span class="num">' + fmtEGP(res.grand_total) + "</span></div>";
      var hint = byId("amount-hint");
      if (hint && res.grand_total !== null && res.grand_total !== undefined) {
        hint.textContent = "افتراضياً: الإجمالي " + fmtEGP(res.grand_total) + " — عدّله إن اختلف مبلغ التحويل.";
      }
    }
    totals += "</div>";
    box.innerHTML = '<div class="store-table-wrap"><table><thead><tr><th>المنتج</th><th>الكمية</th><th>سعر الوحدة</th><th>الإجمالي</th></tr></thead><tbody>' + rows + "</tbody></table></div>" + totals;
    checkAmountMismatch();
  }
  function renderCheckoutFallback(box, known, catalog, errMsg) {
    var total = 0;
    var rows = known.map(function (it) {
      var p = catalog[it.id];
      var line = p.price * it.qty;
      total += line;
      return "<tr><td>" + escapeHtml(p.name) + '</td><td class="num">' + it.qty + '</td><td class="num">' + fmtEGP(line) + "</td></tr>";
    }).join("");
    box.innerHTML = '<div class="store-table-wrap"><table><thead><tr><th>المنتج</th><th>الكمية</th><th>الإجمالي</th></tr></thead><tbody>' + rows + "</tbody></table></div>" +
      '<div class="store-totals"><div class="row"><span>أصناف الطلب (استرشادي)</span><span class="num">' + fmtEGP(total) + "</span></div></div>" +
      '<p class="store-note">تعذّر حساب العروض ورسوم التوصيل الآن' + (errMsg ? " — " + escapeHtml(errMsg) : "") + " — الإجمالي النهائي يُحسب عند تأكيد الطلب.</p>";
  }
  function renderCheckoutSummary() {
    var box = byId("checkout-summary");
    var form = byId("checkout-form");
    if (!box && !form) { return; }
    var cart = loadCart();
    var catalog = catalogMap();
    var known = cart.filter(function (it) { return catalog[it.id]; });
    if (form) {
      var holder = byId("checkout-items");
      if (holder) {
        holder.innerHTML = known.map(function (it) {
          return '<input type="hidden" name="item_id" value="' + it.id + '">' +
            '<input type="hidden" name="item_qty" value="' + it.qty + '">';
        }).join("");
      }
      var submit = form.querySelector('button[type="submit"]');
      if (submit) { submit.disabled = known.length === 0; }
    }
    if (!box) { return; }
    if (known.length === 0) {
      box.innerHTML = '<p class="store-empty">السلة فارغة — <a href="/">أضف منتجات أولاً</a>.</p>';
      return;
    }
    box.innerHTML = '<p class="store-empty">جارٍ حساب الإجمالي…</p>';
    var zoneSel = form ? form.querySelector('select[name="zone"]') : null;
    var zone = zoneSel ? zoneSel.value : "";
    fetch("/api/store/cart-preview", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ items: known.map(function (it) { return { product_id: it.id, qty: it.qty }; }), zone: zone })
    }).then(function (r) { return r.json(); }).then(function (res) {
      if (!res || !res.ok) {
        renderCheckoutFallback(box, known, catalog, res && res.error);
        return;
      }
      renderCheckoutPreview(box, res);
    }).catch(function () {
      renderCheckoutFallback(box, known, catalog, null);
    });
  }
  document.addEventListener("change", function (ev) {
    if (ev.target && ev.target.name === "zone") { renderCheckoutSummary(); }
    if (ev.target && ev.target.name === "payment_method") { updatePaymentUI(); }
    if (ev.target && ev.target.id === "co-receipt-file") { previewReceiptFile(ev.target, byId("receipt-preview")); }
    if (ev.target && ev.target.id === "confirm-receipt-file") { previewReceiptFile(ev.target, byId("confirm-receipt-preview")); }
    if (ev.target && ev.target.id === "co-amount") { checkAmountMismatch(); }
  });
  function previewReceiptFile(input, img) {
    if (!input || !input.files || !input.files[0] || !img) { return; }
    var f = input.files[0];
    if (f.type && f.type.indexOf("image") === 0) {
      img.src = URL.createObjectURL(f);
      img.hidden = false;
    } else { img.hidden = true; }
  }
  function checkAmountMismatch() {
    var warn = byId("amount-warning");
    var amount = byId("co-amount");
    if (!warn || !amount) { return; }
    var grand = window.STORE_GRAND_TOTAL_CENTS;
    if (grand === null || grand === undefined || !amount.value) { warn.hidden = true; return; }
    var entered = Math.round(parseFloat(amount.value) * 100);
    warn.hidden = entered === grand;
  }
  function selectedPaymentMethod() {
    var checked = document.querySelector('input[name="payment_method"]:checked');
    return checked ? checked.value : "Cash";
  }
  function updatePaymentUI() {
    var box = byId("receipt-box");
    if (!box) { return; }
    var method = selectedPaymentMethod();
    box.hidden = method === "Cash";
  }
  // FB F-24: mirror the server exactly (NormalizeEgyptianPhone,
  // internal/store/phone.go — read-only): strip spaces and dashes
  // ONLY (never parens), strip one leading "+", then +20/0020/bare-20
  // (12 digits) prefixes. Anything else is refused by the regex.
  function normalizePhone(raw) {
    var v = String(raw || "").replace(/[\s\-]/g, "");
    if (v.charAt(0) === "+") { v = v.slice(1); }
    if (v.indexOf("0020") === 0) { v = "0" + v.slice(4); }
    else if (v.indexOf("20") === 0 && v.length === 12) { v = "0" + v.slice(2); }
    return v;
  }
  function validEgyptianPhone(raw) {
    return /^01[0125]\d{8}$/.test(normalizePhone(raw));
  }
  var phoneInput = byId("co-phone");
  if (phoneInput) {
    phoneInput.addEventListener("input", function () {
      var err = byId("phone-error");
      if (err) { err.hidden = true; }
    });
  }
  var checkoutForm = byId("checkout-form");
  var checkoutSubmitting = false;
  if (checkoutForm) {
    checkoutForm.addEventListener("submit", function (ev) {
      if (checkoutSubmitting) { return; }
      var phone = byId("co-phone");
      if (phone && !validEgyptianPhone(phone.value)) {
        ev.preventDefault();
        var err = byId("phone-error");
        if (err) { err.hidden = false; }
        phone.focus();
        return;
      }
      var method = selectedPaymentMethod();
      if (method !== "Cash") {
        var fileInput = byId("co-receipt-file");
        var amount = byId("co-amount");
        var ref = byId("co-ref");
        var rerr = byId("receipt-error");
        if (!fileInput || !fileInput.files || !fileInput.files[0] || !amount || !amount.value || !ref || !ref.value.trim()) {
          ev.preventDefault();
          if (rerr) { rerr.hidden = false; }
          toast("يرجى إرفاق صورة إيصال التحويل لإتمام الطلب", true);
          return;
        }
        ev.preventDefault();
        var file = fileInput.files[0];
        var reader = new FileReader();
        reader.onload = function () {
          try {
            sessionStorage.setItem(PENDING_RECEIPT_KEY, JSON.stringify({
              paymentMethod: method, amount: amount.value, reference: ref.value.trim(),
              dataUrl: reader.result, fileName: file.name, fileType: file.type
            }));
          } catch (e) {}
          checkoutSubmitting = true;
          checkoutForm.submit();
        };
        reader.onerror = function () {
          toast("تعذّر قراءة ملف الإيصال — حاول مرة أخرى", true);
        };
        reader.readAsDataURL(file);
      }
    });
  }
  function readParams() {
    var p = new URLSearchParams(window.location.search);
    return {
      search: p.get("search") || "",
      category: p.get("category") || "",
      sort: p.get("sort") || "",
      maxPrice: p.get("maxPrice") ? parseFloat(p.get("maxPrice")) : 100000,
      inStock: p.get("inStock") === "1"
    };
  }
  // FX2-W R2-M2: applyFilters(true) shows the skeleton, hides the
  // grid and defers the real filtering 120ms, so a scroll issued right
  // after the call runs on a display:none grid (a no-op) and nothing
  // re-scrolled afterwards. The optional afterApply callback runs at
  // the end of doApply, once the grid is unhidden and filtered.
  function applyFilters(showSkeleton, afterApply) {
    var grid = byId("store-grid");
    if (!grid) { return; }
    var doApply = function () {
      var params = readParams();
      var sortSel = byId("productSort");
      var slider = byId("max-price");
      var stockBox = byId("in-stock-only");
      var searchInput = byId("store-search");
      if (sortSel && params.sort) { sortSel.value = params.sort; }
      if (slider) { slider.value = params.maxPrice; }
      var label = byId("max-price-label");
      if (label) { label.textContent = params.maxPrice; }
      if (stockBox) { stockBox.checked = params.inStock; }
      if (searchInput && params.search) { searchInput.value = params.search; }
      var sort = sortSel ? sortSel.value : params.sort;
      var maxPrice = slider ? parseFloat(slider.value) : params.maxPrice;
      var inStock = stockBox ? stockBox.checked : params.inStock;
      var q = (searchInput ? searchInput.value : params.search).trim().toLowerCase();
      var catalog = catalogMap();
      var cards = Array.prototype.slice.call(grid.querySelectorAll(".store-card"));
      // FB F-10(e): the count line reads «N منتج متاح» — it counts
      // IN-STOCK cards only, while OOS cards are still DISPLAYED.
      // `displayed` drives the empty panel; `visible` drives the line.
      var visible = 0;
      var displayed = 0;
      cards.forEach(function (card) {
        var id = parseInt(card.getAttribute("data-product-id"), 10);
        var p = catalog[id];
        var name = (card.getAttribute("data-product-name") || "").toLowerCase();
        var cat = (card.getAttribute("data-product-category") || "").toLowerCase();
        var priceCents = parseInt(card.getAttribute("data-price-cents") || "0", 10);
        var ok = true;
        if (q && name.indexOf(q) === -1 && cat.indexOf(q) === -1) { ok = false; }
        if (priceCents / 100 > maxPrice) { ok = false; }
        if (inStock && p && p.stock !== null && p.stock !== undefined && p.stock <= 0) { ok = false; }
        card.style.display = ok ? "" : "none";
        if (ok) {
          displayed += 1;
          if (!p || p.stock === null || p.stock === undefined || p.stock > 0) { visible += 1; }
        }
      });
      if (sort === "price_asc" || sort === "price_desc" || sort === "name_asc") {
        var ordered = cards.slice().sort(function (a, b) {
          if (sort === "name_asc") {
            return (a.getAttribute("data-product-name") || "").localeCompare(b.getAttribute("data-product-name") || "", "ar");
          }
          var pa = parseInt(a.getAttribute("data-price-cents") || "0", 10);
          var pb = parseInt(b.getAttribute("data-price-cents") || "0", 10);
          return sort === "price_asc" ? pa - pb : pb - pa;
        });
        ordered.forEach(function (card) { grid.appendChild(card); });
      }
      var count = byId("product-count");
      if (count) { count.textContent = "عرض المنتجات: " + visible + " منتج متاح"; }
      var empty = byId("store-empty-panel");
      if (empty) { empty.hidden = displayed !== 0; }
      var skel = byId("store-skeletons");
      if (skel) { skel.hidden = true; }
      grid.hidden = false;
      if (afterApply) { afterApply(); }
    };
    if (showSkeleton) {
      var skel2 = byId("store-skeletons");
      if (skel2) { skel2.hidden = false; }
      grid.hidden = true;
      setTimeout(doApply, 120);
    } else { doApply(); }
  }
  function syncParamsToUrl() {
    var sortSel = byId("productSort");
    var slider = byId("max-price");
    var stockBox = byId("in-stock-only");
    var searchInput = byId("store-search");
    var p = new URLSearchParams(window.location.search);
    if (searchInput && searchInput.value.trim()) { p.set("search", searchInput.value.trim()); } else { p.delete("search"); }
    if (sortSel && sortSel.value) { p.set("sort", sortSel.value); } else { p.delete("sort"); }
    if (slider) { p.set("maxPrice", slider.value); }
    if (stockBox && stockBox.checked) { p.set("inStock", "1"); } else { p.delete("inStock"); }
    var qs = p.toString();
    var url = window.location.pathname + (qs ? "?" + qs : "") + window.location.hash;
    window.history.replaceState(null, "", url);
  }
  var sortSelEl = byId("productSort");
  if (sortSelEl) { sortSelEl.addEventListener("change", function () { syncParamsToUrl(); applyFilters(true); }); }
  var sliderEl = byId("max-price");
  if (sliderEl) {
    sliderEl.addEventListener("input", function () {
      var label = byId("max-price-label");
      if (label) { label.textContent = sliderEl.value; }
      syncParamsToUrl();
      applyFilters(false);
    });
    // FB F-15: the server is the source of truth — products above the
    // slider cap are never in the DOM, so live filtering alone can
    // never widen the catalog. On release ('change'), if the value
    // differs from the maxPrice this page loaded with, navigate to
    // the same URL with maxPrice=<value> (other params preserved by
    // syncParamsToUrl) so the server re-renders the wider catalog.
    // Dragging keeps the live DOM filtering from the 'input' handler.
    var initialMaxPrice = readParams().maxPrice;
    sliderEl.addEventListener("change", function () {
      var v = parseFloat(sliderEl.value);
      if (v === initialMaxPrice) { return; }
      var p = new URLSearchParams(window.location.search);
      p.set("maxPrice", sliderEl.value);
      var qs = p.toString();
      window.location.href = window.location.pathname + (qs ? "?" + qs : "") + window.location.hash;
    });
  }
  var stockEl = byId("in-stock-only");
  if (stockEl) { stockEl.addEventListener("change", function () { syncParamsToUrl(); applyFilters(true); }); }
  function clearFilters() {
    window.location.href = "/";
  }
  var clearBtn = byId("clear-filters");
  if (clearBtn) { clearBtn.addEventListener("click", clearFilters); }
  var emptyClear = byId("empty-clear-filters");
  if (emptyClear) { emptyClear.addEventListener("click", clearFilters); }
  var retryBtn = byId("store-retry");
  if (retryBtn) { retryBtn.addEventListener("click", function () { window.location.reload(); }); }
  var searchForm = byId("store-search-form");
  var searchInput = byId("store-search");
  if (searchInput) {
    searchInput.addEventListener("input", function () {
      if (byId("store-grid")) { syncParamsToUrl(); applyFilters(false); }
    });
  }
  if (searchForm) {
    searchForm.addEventListener("submit", function (ev) {
      if (byId("store-grid")) {
        ev.preventDefault();
        syncParamsToUrl();
        // FX2-W R2-M2: scroll AFTER the deferred apply completes —
        // scrolling here would hit the hidden grid (see applyFilters).
        applyFilters(true, function () {
          var grid = byId("store-grid");
          if (grid) { grid.scrollIntoView(); }
        });
      }
    });
  }
  var decBtn = byId("detail-dec");
  var incBtn = byId("detail-inc");
  var qtyInput = byId("detail-qty");
  if (decBtn && qtyInput) { decBtn.addEventListener("click", function () { var v = parseInt(qtyInput.value, 10) || 1; qtyInput.value = Math.max(parseInt(qtyInput.min, 10) || 1, v - 1); }); }
  if (incBtn && qtyInput) { incBtn.addEventListener("click", function () { var v = parseInt(qtyInput.value, 10) || 1; qtyInput.value = Math.min(parseInt(qtyInput.max, 10) || 1000, v + 1); }); }
  function statusLabelOf(order) {
    if (!order) { return ""; }
    if (order.status_ar) { return order.status_ar; }
    if (order.statusAr) { return order.statusAr; }
    if (typeof order.status === "number" || (typeof order.status === "string" && /^[0-9]+$/.test(order.status))) {
      return STATUS_AR[String(order.status)] || String(order.status);
    }
    return order.status || "";
  }
  function renderTrackResult(order, box) {
    if (!box) { return; }
    var num = order.order_id || order.orderNumber || order.order_number || order.id || "";
    var total = (order.total !== undefined && order.total !== null) ? fmtEGP(order.total) : "";
    var feeRaw = (order.delivery_fee !== undefined && order.delivery_fee !== null) ? order.delivery_fee : order.deliveryFee;
    var fee = (feeRaw !== undefined && feeRaw !== null) ? (feeRaw === 0 ? "مجاني" : fmtEGP(feeRaw)) : "";
    var items = order.items || order.lines || [];
    var itemsHtml = items.map(function (it) {
      var name = it.name || it.productName || "";
      var qty = (it.qty !== undefined && it.qty !== null) ? fmtQty(it.qty) : (it.quantity || "");
      var price = (it.unit_price !== undefined) ? fmtEGP(it.unit_price) : ((it.unitPrice !== undefined) ? fmtEGP(it.unitPrice) : ((it.price !== undefined) ? fmtEGP(it.price) : ""));
      return '<div class="store-line-item"><span>' + escapeHtml(name) + " × " + escapeHtml(String(qty)) + "</span><span class=\"num\">" + price + "</span></div>";
    }).join("");
    var note = order.note || order.notes || "";
    var cancelReason = order.cancelReason || order.cancel_reason || "";
    var returnReason = order.returnReason || order.return_reason || "";
    var banner = "";
    if (String(order.status) === "10" || statusLabelOf(order) === "ملغى") { banner = '<p class="store-alert err">تم إلغاء هذا الطلب</p>'; }
    if (String(order.status) === "5" || statusLabelOf(order) === "تم الإرجاع") { banner = '<p class="store-alert err">تم إرجاع هذا الطلب</p>'; }
    box.innerHTML = '<div class="store-panel"><h3>طلب رقم <span class="num" dir="ltr">' + escapeHtml(String(num)) + '</span></h3>' +
      banner +
      '<p>حالة الطلب: ' + escapeHtml(statusLabelOf(order)) + '</p>' +
      (total ? '<p>المبلغ الإجمالي: <span class="num">' + total + '</span></p>' : "") +
      (fee ? '<p>رسوم التوصيل: ' + fee + '</p>' : "") +
      itemsHtml +
      (note ? '<p>ملاحظة: ' + escapeHtml(note) + '</p>' : "") +
      (cancelReason ? '<p>سبب الإلغاء: ' + escapeHtml(cancelReason) + '</p>' : "") +
      (returnReason ? '<p>سبب الإرجاع: ' + escapeHtml(returnReason) + '</p>' : "") +
      '<p class="store-note">تم العثور على الطلب ' + escapeHtml(String(num)) + ' — حالته: ' + escapeHtml(statusLabelOf(order)) + '</p></div>';
  }
  function trackError(box, msg) {
    if (box) { box.innerHTML = '<p class="store-alert err" role="alert">' + escapeHtml(msg) + '</p>'; }
  }
  function lookupByToken(orderId, token, box, done) {
    fetch("/api/store/track?order_id=" + encodeURIComponent(orderId) + "&token=" + encodeURIComponent(token)).then(function (r) { return r.json(); }).then(function (res) {
      var order = res && (res.order || res.data || res);
      if (!res || res.ok === false || !order || (!order.id && !order.orderNumber && !order.order_number && !order.order_id)) {
        trackError(box, "رمز التتبع غير صحيح — تأكد من الرمز وحاول مرة أخرى.");
        if (done) { done(null); }
        return;
      }
      renderTrackResult(order, box);
      if (done) { done(order); }
    }).catch(function () {
      trackError(box, "تعذر تتبع الطلب — حاول مرة أخرى.");
      if (done) { done(null); }
    });
  }
  function lookupByPhone(phone, orderId, box) {
    fetch("/api/store/track-by-phone?order_id=" + encodeURIComponent(orderId) + "&phone=" + encodeURIComponent(phone))
      .then(function (r) { return r.json(); }).then(function (res) {
        var order = res && (res.order || res.data || res);
        if (!res || res.ok === false || !order || (!order.id && !order.orderNumber && !order.order_number && !order.order_id)) {
          trackError(box, "الطلب غير موجود — تأكد من رقم الطلب.");
          return;
        }
        renderTrackResult(order, box);
      }).catch(function () {
        trackError(box, "تعذر تتبع الطلب — حاول مرة أخرى.");
      });
  }
  var tokenForm = byId("track-token-form");
  if (tokenForm) {
    tokenForm.addEventListener("submit", function (ev) {
      ev.preventDefault();
      var box = byId("track-result");
      var orderId = byId("track-order").value.trim();
      var token = byId("track-token").value.trim();
      if (!orderId || !token) { trackError(box, "أدخل رقم الطلب ورمز التتبع."); return; }
      box.innerHTML = '<p class="store-empty">جارٍ تتبع الطلب…</p>';
      lookupByToken(orderId, token, box, null);
    });
  }
  var phoneForm = byId("track-phone-form");
  if (phoneForm) {
    phoneForm.addEventListener("submit", function (ev) {
      ev.preventDefault();
      var box = byId("track-result");
      var phone = byId("replay-phone").value.trim();
      var orderId = byId("replay-order").value.trim();
      if (!orderId) { trackError(box, "أدخل رقم الطلب أولاً"); return; }
      if (!validEgyptianPhone(phone)) { trackError(box, "أدخل رقم هاتف مصري صحيح من 11 رقماً"); return; }
      box.innerHTML = '<p class="store-empty">جاري البحث...</p>';
      lookupByPhone(normalizePhone(phone), orderId, box);
    });
  }
  var footerForm = byId("footer-track-form");
  if (footerForm) {
    footerForm.addEventListener("submit", function (ev) {
      ev.preventDefault();
      var result = byId("footer-track-result");
      var orderId = byId("footer-track-order").value.trim();
      var token = byId("footer-track-token").value.trim();
      if (!orderId || !token) {
        if (result) { result.textContent = "أدخل رقم الطلب (مثال: 12) ورمز التتبع."; }
        return;
      }
      if (result) { result.textContent = "جارٍ تتبع الطلب…"; }
      var box = document.createElement("div");
      lookupByToken(orderId, token, box, function (order) {
        if (order) {
          // FB F-14: the track API returns order_id only — same key
          // renderTrackResult uses.
          if (result) { result.textContent = "طلب " + (order.order_id || order.orderNumber || order.order_number || order.id) + " — حالة الطلب: " + statusLabelOf(order); }
        } else if (result) { result.textContent = "رمز التتبع غير صحيح — تأكد من الرمز وحاول مرة أخرى."; }
      });
    });
  }
  try {
    var last = JSON.parse(localStorage.getItem(LAST_ORDER_KEY) || "null");
    if (last && last.orderNumber) {
      var lastEl = byId("footer-last-order");
      if (lastEl) { lastEl.textContent = " — آخر طلب على هذا الجهاز: " + last.orderNumber; }
      var fo = byId("footer-track-order");
      if (fo && !fo.value) { fo.value = last.orderNumber; }
      var ft = byId("footer-track-token");
      if (ft && last.token && !ft.value) { ft.value = last.token; }
      var to = byId("track-order");
      if (to && !to.value) { to.value = last.orderNumber; }
      var tt = byId("track-token");
      if (tt && last.token && !tt.value) { tt.value = last.token; }
    }
  } catch (e) {}
  document.addEventListener("click", function (ev) {
    var btn = ev.target && ev.target.closest ? ev.target.closest("[data-copy-text]") : null;
    if (!btn) { return; }
    var text = btn.getAttribute("data-copy-text") || "";
    var label = btn.getAttribute("data-copy-label") || "النص";
    var done = function () { toast("تم نسخ " + label); };
    if (navigator.clipboard && navigator.clipboard.writeText) {
      navigator.clipboard.writeText(text).then(done, function () { toast("تعذّر النسخ — انسخ الرمز يدوياً", true); });
    } else {
      var ta = document.createElement("textarea");
      ta.value = text;
      document.body.appendChild(ta);
      ta.select();
      try { document.execCommand("copy"); done(); } catch (e) { toast("تعذّر النسخ — انسخ الرمز يدوياً", true); }
      document.body.removeChild(ta);
    }
  });
  var copyTokenBtn = byId("copy-token-btn");
  if (copyTokenBtn) {
    copyTokenBtn.addEventListener("click", function () {
      var tokenEl = byId("guest-token");
      var token = tokenEl ? tokenEl.textContent : "";
      if (!token) { return; }
      var done = function () { toast("تم نسخ رمز التتبع"); };
      if (navigator.clipboard && navigator.clipboard.writeText) {
        navigator.clipboard.writeText(token).then(done, function () { toast("تعذّر النسخ — انسخ الرمز يدوياً", true); });
      } else {
        // FB F-25: same textarea+execCommand fallback as the generic
        // [data-copy-text] handler — never a silent no-op.
        var ta = document.createElement("textarea");
        ta.value = token;
        document.body.appendChild(ta);
        ta.select();
        try { document.execCommand("copy"); done(); } catch (e) { toast("تعذّر النسخ — انسخ الرمز يدوياً", true); }
        document.body.removeChild(ta);
      }
    });
  }
  var topBtn = byId("back-to-top");
  if (topBtn) {
    window.addEventListener("scroll", function () {
      topBtn.hidden = window.scrollY < 400;
    });
    topBtn.addEventListener("click", function () {
      window.scrollTo({ top: 0, behavior: "smooth" });
    });
  }
  var confirmPanel = document.querySelector("[data-order-id]");
  if (confirmPanel) {
    var orderId = confirmPanel.getAttribute("data-order-id");
    var payMethod = confirmPanel.getAttribute("data-payment-method") || "Cash";
    var token = "";
    if (typeof window.STORE_ORDER_TOKEN === "string" && window.STORE_ORDER_TOKEN) { token = window.STORE_ORDER_TOKEN; }
    try {
      var saved = JSON.parse(localStorage.getItem(LAST_ORDER_KEY) || "null");
      if (!token && saved && String(saved.orderNumber) === String(orderId) && saved.token) { token = saved.token; }
      localStorage.setItem(LAST_ORDER_KEY, JSON.stringify({ orderNumber: orderId, token: token || null }));
    } catch (e) {}
    if (token) {
      var panel = byId("guest-token-panel");
      var tokenEl = byId("guest-token");
      if (panel && tokenEl) { tokenEl.textContent = token; panel.hidden = false; }
    }
    var uploadPanel = byId("receipt-upload-panel");
    var pending = null;
    try { pending = JSON.parse(sessionStorage.getItem(PENDING_RECEIPT_KEY) || "null"); } catch (e) {}
    var evidenceMissing = uploadPanel && uploadPanel.getAttribute("data-evidence-missing") === "true";
    var evidenceOk = uploadPanel && uploadPanel.getAttribute("data-evidence-ok") === "true";
    if (uploadPanel && (evidenceMissing || (pending && payMethod !== "Cash" && !evidenceOk))) {
      uploadPanel.hidden = false;
      if (pending) {
        var pa = byId("confirm-amount");
        var pr = byId("confirm-ref");
        if (pa && pending.amount) { pa.value = pending.amount; }
        if (pr && pending.reference) { pr.value = pending.reference; }
      }
    }
    var uploadForm = byId("receipt-upload-form");
    if (uploadForm) {
      uploadForm.addEventListener("submit", function (ev) {
        ev.preventDefault();
        uploadReceipt(orderId, payMethod, token, false);
      });
    }
    var retryUpload = byId("receipt-retry");
    if (retryUpload) {
      retryUpload.addEventListener("click", function () { uploadReceipt(orderId, payMethod, token, true); });
    }
  }
  function uploadReceipt(orderId, payMethod, token, isRetry) {
    var fileInput = byId("confirm-receipt-file");
    var amount = byId("confirm-amount");
    var ref = byId("confirm-ref");
    var failed = byId("receipt-failed");
    var okBox = byId("receipt-ok");
    var retryBtn = byId("receipt-retry");
    var pending = null;
    try { pending = JSON.parse(sessionStorage.getItem(PENDING_RECEIPT_KEY) || "null"); } catch (e) {}
    var doPost = function (file) {
      var fd = new FormData();
      fd.append("orderId", orderId);
      fd.append("paymentMethod", payMethod);
      fd.append("amount", amount ? amount.value : (pending ? pending.amount : ""));
      fd.append("referenceNumber", ref ? ref.value : (pending ? pending.reference : ""));
      fd.append("file", file);
      var headers = {};
      if (token) { headers["X-Guest-Access-Token"] = token; }
      fetch("/api/store/upload-payment-evidence", { method: "POST", headers: headers, body: fd })
        .then(function (r) { return r.json(); }).then(function (res) {
          if (!res || res.ok === false) { throw new Error("upload failed"); }
          if (failed) { failed.hidden = true; }
          if (okBox) { okBox.hidden = false; }
          if (retryBtn) { retryBtn.hidden = true; }
          try { sessionStorage.removeItem(PENDING_RECEIPT_KEY); } catch (e) {}
          toast("تم استلام إيصال التحويل");
        }).catch(function () {
          if (failed) { failed.hidden = false; }
          if (retryBtn) { retryBtn.hidden = false; }
          toast("تم إنشاء طلبك، لكن رفع إيصال التحويل فشل.", true);
        });
    };
    if (fileInput && fileInput.files && fileInput.files[0]) {
      if (!amount || !amount.value || !ref || !ref.value.trim()) { toast("يرجى إرفاق صورة إيصال التحويل لإتمام الطلب", true); return; }
      doPost(fileInput.files[0]);
      return;
    }
    if (pending && pending.dataUrl) {
      fetch(pending.dataUrl).then(function (r) { return r.blob(); }).then(function (blob) {
        var file = new File([blob], pending.fileName || "receipt", { type: pending.fileType || "image/jpeg" });
        doPost(file);
      }).catch(function () {
        if (failed) { failed.hidden = false; }
        if (retryBtn) { retryBtn.hidden = true; }
      });
      return;
    }
    toast("يرجى إرفاق صورة إيصال التحويل لإتمام الطلب", true);
  }
  // Lane M: hero slider. Slides are server-rendered; JS only
  // advances them. Auto-advance every 6 s, paused on hover, on
  // focus inside the slider, and while the tab is hidden; never
  // auto-advances under prefers-reduced-motion (manual controls
  // still work). Dots/arrows are native buttons; ArrowLeft moves to
  // the next slide and ArrowRight to the previous (RTL visual
  // direction). Without JS the controls stay hidden (CSS) and the
  // first slide stays visible.
  var HERO_SLIDE_MS = 6000;
  function initHeroSlider() {
    var slider = byId("hero-slider");
    if (!slider) { return; }
    var slides = Array.prototype.slice.call(slider.querySelectorAll("[data-hero-slide]"));
    if (slides.length <= 1) { return; }
    var dots = Array.prototype.slice.call(slider.querySelectorAll("[data-hero-dot]"));
    var prevBtn = slider.querySelector("[data-hero-prev]");
    var nextBtn = slider.querySelector("[data-hero-next]");
    var current = 0;
    var timer = null;
    var paused = false;
    slider.classList.add("js-on");
    dots.forEach(function (d, i) { d.setAttribute("aria-label", "الشريحة " + (i + 1)); });
    slides.forEach(function (s, i) { s.setAttribute("aria-label", "شريحة " + (i + 1) + " من " + slides.length); });
    function show(n) {
      current = ((n % slides.length) + slides.length) % slides.length;
      slides.forEach(function (s, i) { s.classList.toggle("is-active", i === current); });
      dots.forEach(function (d, i) {
        d.classList.toggle("is-active", i === current);
        if (i === current) { d.setAttribute("aria-current", "true"); } else { d.removeAttribute("aria-current"); }
      });
    }
    function stop() { if (timer) { clearInterval(timer); timer = null; } }
    function start() {
      if (prefersReducedMotion() || paused || document.hidden) { return; }
      stop();
      timer = setInterval(function () { show(current + 1); }, HERO_SLIDE_MS);
    }
    function go(n) { show(n); start(); }
    if (prevBtn) { prevBtn.addEventListener("click", function () { go(current - 1); }); }
    if (nextBtn) { nextBtn.addEventListener("click", function () { go(current + 1); }); }
    dots.forEach(function (d, i) { d.addEventListener("click", function () { go(i); }); });
    slider.addEventListener("mouseenter", function () { paused = true; stop(); });
    slider.addEventListener("mouseleave", function () { paused = false; start(); });
    slider.addEventListener("focusin", function () { paused = true; stop(); });
    slider.addEventListener("focusout", function () { paused = false; start(); });
    slider.addEventListener("keydown", function (ev) {
      if (ev.key === "ArrowLeft") { ev.preventDefault(); go(current + 1); }
      if (ev.key === "ArrowRight") { ev.preventDefault(); go(current - 1); }
    });
    document.addEventListener("visibilitychange", function () {
      if (document.hidden) { stop(); } else { start(); }
    });
    start();
  }
  // Lane M: scroll-reveal on product cards. The hidden start state
  // is applied only by adding .store-reveal-on to the grid, so cards
  // render normally with JS off. IntersectionObserver reveals each
  // card as it enters the viewport, staggered 60ms per column;
  // reduced motion (or no IntersectionObserver) reveals all at once.
  function initScrollReveal() {
    var grid = byId("store-grid");
    if (!grid) { return; }
    var cards = Array.prototype.slice.call(grid.querySelectorAll(".store-card"));
    if (cards.length === 0) { return; }
    grid.classList.add("store-reveal-on");
    if (prefersReducedMotion() || !("IntersectionObserver" in window)) {
      cards.forEach(function (c) { c.classList.add("is-visible"); });
      return;
    }
    var io = new IntersectionObserver(function (entries) {
      entries.forEach(function (entry) {
        if (!entry.isIntersecting) { return; }
        var el = entry.target;
        io.unobserve(el);
        el.classList.add("is-visible");
        setTimeout(function () { el.style.transitionDelay = ""; }, 500);
      });
    }, { threshold: 0.1 });
    cards.forEach(function (card, i) {
      card.style.transitionDelay = ((i % 4) * 60) + "ms";
      io.observe(card);
    });
  }
  // Lane M: flat shadow on the (already sticky) header once scrolled.
  function initStickyHeader() {
    var header = document.querySelector(".store-header");
    if (!header) { return; }
    var ticking = false;
    function update() {
      ticking = false;
      header.classList.toggle("is-scrolled", window.scrollY > 8);
    }
    window.addEventListener("scroll", function () {
      if (!ticking) { ticking = true; requestAnimationFrame(update); }
    }, { passive: true });
    update();
  }
  // Lane M: keep the active category chip visible inside the
  // horizontally scrolling chips row (server links unchanged:
  // /?category=… — the server filter still does the filtering).
  // FX-W A-H1: NEVER scroll the page here. The old call scrolled the
  // whole document on every home load (the chips row sits near the page
  // bottom, so the hero was off-screen on arrival: scrollY 6005
  // @1600 / 9475 @360). Scroll the chips CONTAINER horizontally
  // only, and only when the active chip is not fully visible in it.
  // FX2-W R2-M1: the sign must NOT flip in RTL. Rect math is
  // viewport-based, and in Chrome RTL scrollLeft is 0 at the start
  // (rightmost) position and goes NEGATIVE as content scrolls, so
  // adding the viewport-relative dx moves the chip into view in both
  // directions. The old `rtl ? -dx : dx` inverted it: on
  // /?category=موبايلات @360 the active chip sat at left=-293..-211
  // (off-screen, scrollLeft clamped to 1), while `scrollLeft += dx`
  // lands it at 11–93, fully visible (R2-A empirical proof).
  function initChips() {
    var chips = byId("store-chips");
    if (!chips) { return; }
    var active = chips.querySelector("a.active");
    if (!active) { return; }
    var cr = chips.getBoundingClientRect();
    var ar = active.getBoundingClientRect();
    if (ar.left < cr.left || ar.right > cr.right) {
      var dx = (ar.left + ar.width / 2) - (cr.left + cr.width / 2);
      chips.scrollLeft += dx;
    }
  }
  // FB F-22: a failure during initialisation must surface the error
  // panel (with its working retry) instead of leaving a half-dead page.
  try {
    updatePaymentUI();
    enhanceCards();
    updateBadge();
    renderCart();
    renderDrawer();
    renderCheckoutSummary();
    applyFilters(false);
    initHeroSlider();
    initScrollReveal();
    initStickyHeader();
    initChips();
  } catch (e) {
    showStoreError();
  }
})();
