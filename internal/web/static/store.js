// Public storefront cart (Lane A): localStorage only (DECISIONS Q4).
// The server never trusts this data — checkout sends product ids +
// quantities only, and the server reprices everything from the live DB.
// Prices shown here are DISPLAY ONLY.
(function () {
  var KEY = "cashierpos_cart";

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
    return loadCart().reduce(function (n, it) { return n + it.qty; }, 0);
  }

  function updateBadge() {
    var badge = document.getElementById("cart-badge");
    if (!badge) { return; }
    var n = cartCount();
    badge.textContent = n;
    badge.hidden = n === 0;
  }

  function fmtEGP(cents) {
    return (cents / 100).toFixed(2) + " ج.م";
  }

  function catalogMap() {
    var map = {};
    (window.STORE_CATALOG || []).forEach(function (p) { map[p.id] = p; });
    return map;
  }

  // Add-to-cart buttons (home grid + product detail).
  document.addEventListener("click", function (ev) {
    var btn = ev.target && ev.target.closest ? ev.target.closest("[data-add-to-cart]") : null;
    if (!btn) { return; }
    var id = parseInt(btn.getAttribute("data-add-to-cart"), 10);
    if (!id || id <= 0) { return; }
    var qty = 1;
    var qtyInputId = btn.getAttribute("data-add-to-cart-qty");
    if (qtyInputId) {
      var input = document.getElementById(qtyInputId);
      if (input) {
        var v = parseInt(input.value, 10);
        if (Number.isInteger(v) && v > 0 && v <= 1000) { qty = v; }
      }
    }
    var cart = loadCart();
    var found = false;
    cart.forEach(function (it) {
      if (it.id === id) { it.qty = Math.min(it.qty + qty, 100000); found = true; }
    });
    if (!found) { cart.push({ id: id, qty: qty }); }
    saveCart(cart);
    var old = btn.textContent;
    btn.textContent = "تمت الإضافة";
    btn.disabled = true;
    setTimeout(function () { btn.textContent = old; btn.disabled = false; }, 1200);
  });

  // Cart page: render the table from localStorage + the fresh catalog.
  function renderCart() {
    var root = document.getElementById("cart-root");
    if (!root) { return; }
    var cart = loadCart();
    var catalog = catalogMap();
    var checkoutBtn = document.getElementById("cart-checkout-btn");
    var known = cart.filter(function (it) { return catalog[it.id]; });
    if (known.length === 0) {
      root.innerHTML = '<p class="store-empty">السلة فارغة.</p>';
      if (checkoutBtn) { checkoutBtn.style.display = "none"; }
      return;
    }
    if (checkoutBtn) { checkoutBtn.style.display = ""; }
    var total = 0;
    var rows = known.map(function (it) {
      var p = catalog[it.id];
      var line = p.price * it.qty;
      total += line;
      return '<tr><td><a href="/store/product/' + p.id + '">' + escapeHtml(p.name) + "</a></td>" +
        '<td><button type="button" class="btn btn-small" data-cart-dec="' + p.id + '">−</button> ' +
        '<span class="num">' + it.qty + "</span> " +
        '<button type="button" class="btn btn-small" data-cart-inc="' + p.id + '">+</button></td>' +
        '<td class="num col-unit">' + fmtEGP(p.price) + "</td>" +
        '<td class="num">' + fmtEGP(line) + "</td>" +
        '<td><button type="button" class="btn btn-small" data-cart-remove="' + p.id + '">حذف</button></td></tr>';
    }).join("");
    root.innerHTML = '<div class="store-table-wrap store-cart-wrap"><table><thead><tr><th>المنتج</th><th>الكمية</th><th class="col-unit">سعر الوحدة</th><th>الإجمالي</th><th></th></tr></thead>' +
      "<tbody>" + rows + "</tbody></table></div>" +
      '<div class="store-totals"><div class="row grand"><span>الإجمالي (استرشادي)</span><span class="num">' + fmtEGP(total) + "</span></div></div>";
  }

  function escapeHtml(s) {
    return String(s).replace(/&/g, "&amp;").replace(/</g, "&lt;").replace(/>/g, "&gt;").replace(/"/g, "&quot;");
  }

  // Cart page qty/remove buttons (delegated).
  document.addEventListener("click", function (ev) {
    var t = ev.target && ev.target.closest ? ev.target.closest("[data-cart-inc],[data-cart-dec],[data-cart-remove]") : null;
    if (!t) { return; }
    var id = parseInt(t.getAttribute("data-cart-inc") || t.getAttribute("data-cart-dec") || t.getAttribute("data-cart-remove"), 10);
    var cart = loadCart();
    if (t.hasAttribute("data-cart-remove")) {
      cart = cart.filter(function (it) { return it.id !== id; });
    } else {
      cart.forEach(function (it) {
        if (it.id !== id) { return; }
        if (t.hasAttribute("data-cart-inc")) { it.qty = Math.min(it.qty + 1, 100000); }
        if (t.hasAttribute("data-cart-dec")) { it.qty = it.qty - 1; }
      });
      cart = cart.filter(function (it) { return it.qty > 0; });
    }
    saveCart(cart);
    renderCart();
    renderCheckoutSummary();
  });

  // Checkout page: SERVER-side breakdown (POST /api/store/cart-preview).
  // The browser cart only holds ids + quantities; the preview evaluates
  // them with the live promo engine — per-line promos, invoice-level
  // promos, the zone fee, and any buy-X-get-Y free-unit grant — so the
  // customer sees exactly what submit will charge, including free
  // goods the confirmation page (DB-loaded) cannot re-derive. If the
  // preview fails, fall back to the catalog display-only summary and
  // say so; the server still reprices at submit.
  function fmtQty(milli) {
    return parseFloat((milli / 1000).toFixed(3)).toString();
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
      '<div class="row"><span>أصناف الطلب (قبل الخصم)</span><span class="num">' + fmtEGP(res.items_gross) + "</span></div>";
    if (promoSaved > 0) {
      totals += '<div class="row"><span>خصم العروض' + (res.invoice_offer ? " — " + escapeHtml(res.invoice_offer) : "") + '</span><span class="num">− ' + fmtEGP(promoSaved) + "</span></div>";
    }
    if (res.zone_fee === null || res.zone_fee === undefined) {
      totals += '<div class="row"><span>رسوم التوصيل</span><span>اختر المنطقة لعرض الرسوم</span></div>' +
        '<div class="row grand"><span>الإجمالي</span><span>يُحسب بعد اختيار المنطقة</span></div>';
    } else {
      totals += '<div class="row"><span>رسوم التوصيل (' + escapeHtml(res.zone) + ')</span><span class="num">' + (res.zone_fee === 0 ? "مجاني" : fmtEGP(res.zone_fee)) + "</span></div>" +
        '<div class="row grand"><span>الإجمالي</span><span class="num">' + fmtEGP(res.grand_total) + "</span></div>";
    }
    totals += "</div>";
    box.innerHTML = '<div class="store-table-wrap"><table><thead><tr><th>المنتج</th><th>الكمية</th><th>سعر الوحدة</th><th>الإجمالي</th></tr></thead><tbody>' + rows + "</tbody></table></div>" + totals;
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
      '<p class="store-cat">تعذّر حساب العروض ورسوم التوصيل الآن' + (errMsg ? " — " + escapeHtml(errMsg) : "") + " — الإجمالي النهائي يُحسب عند تأكيد الطلب.</p>";
  }

  function renderCheckoutSummary() {
    var box = document.getElementById("checkout-summary");
    var form = document.getElementById("checkout-form");
    if (!box && !form) { return; }
    var cart = loadCart();
    var catalog = catalogMap();
    var known = cart.filter(function (it) { return catalog[it.id]; });
    if (form) {
      var holder = document.getElementById("checkout-items");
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

  // Zone change re-evaluates the preview (fee + grand total).
  document.addEventListener("change", function (ev) {
    if (ev.target && ev.target.name === "zone") { renderCheckoutSummary(); }
  });

  updateBadge();
  renderCart();
  renderCheckoutSummary();
})();
