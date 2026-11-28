# Go CashierPOS — Unslop Audit

- Scope: `internal/web/templates/` (64 `.html` files, 4,195 lines) + `internal/web/static/style.css` (287 lines), repo `danielparker22132-coder/cashierpos-go`, main HEAD `e055644`.
- Date: 2026-11-28. Auditor: audit worker (coordinator's pass; no files edited, nothing pushed or deployed).
- Method: full read of `style.css`, `layout.html`, `hub.html`, `login.html`, `icons.html`, `sales/sales.html`, `reports/reports_dashboard.html`, `settings/settings_page.html`, `error.html`, `sales/sale_print.html`, `products/products.html`, `notifications/notifications_manage.html`, `zones/zones.html`; targeted greps over all remaining templates for emoji, gradients, glows, motion, uppercase, `!`, hype words, raw hex, inline styles, `<b>`/`<strong>`, placeholders, number/date formats; visual check of `screenshots/01-hub.png`, `02-sales.png`, `01-login.png` + mtimes of all 13 screenshots vs template mtimes.
- Verdict: **light-to-moderate slop, not heavy.** The chrome is already mostly calm: zero emoji, zero gradients, zero glows, zero looping motion, zero uppercase tracked labels, zero exclamation marks, zero hype words, one 18px/1.5-stroke icon set, one orange accent, named transitions, one easing curve. The slop that remains is concentrated in five places: (1) five raw-hex hue-coded hub chips including purple; (2) 65 inline `style="…"` attributes carrying off-grid/em-based sizes; (3) 37 `<b>`/`<strong>` (browser 700 weight) against a 400/500/600 system; (4) raw Latin enum values (`retail`, `Cash`) rendered in Arabic tables; (5) copy overclaims (`المراقبة الذكية`, `تنبيه عمليات فوري`) plus one wrong zone name. Polish mode per the skill: fix what is listed, keep the palette/type/layout, do not invent a new theme.
- **Total signs found: 75** — Spacing 18, Color 10, Icons 3, Copy 13, Type 8, Layout 10, Details 8, Visuals 5, Motion 0.

## 1. Spacing — 18 signs

- S1 `internal/web/static/style.css:109` — `main{max-width:1250px}` — 1250 is not a multiple of 4, and is below the token cap of 1440–1600.
- S2 `internal/web/static/style.css:104` — nav links `padding:4px 6px` — 6px is off the 4px grid; the resulting nav row is ~28px tall, below the 32–36 token range.
- S3 `internal/web/static/style.css:59-60` — icons nudged off the line with `vertical-align:-3px` and `vertical-align:-4px` (stray translates instead of alignment).
- S4 `internal/web/static/style.css:106` — active nav `outline-offset:-2px` — a negative nudge; use a surface step + hairline instead.
- S5 `internal/web/templates/hub.html:157-161` — section chips carry `border-top:3px solid …` — 3px is off-grid (and raw hex; see C1–C5).
- S6 `internal/web/templates/vendors/vendors_purchase_form.html:3` — form `max-width:1210px` — 1210 is not a multiple of 4.
- S7 `internal/web/templates/vendors/vendors_purchase_form.html:17,24,31,38,45` — product inputs `min-width:31em` (×5 identical one-offs).
- S8 `internal/web/templates/vendors/vendors_purchase_form.html:20,27,34,41,48` — batch inputs `min-width:7.7em` + `padding:12px 4px`, and their `<td>`s `padding:8px 4px` (×5 each) — 7.7em is arbitrary; 4px horizontal padding fights the 12px input padding everywhere else.
- S9 `internal/web/static/style.css:110,116` — width guards in em, not the grid: product `min-width:26em`, batch `max-width:3.9em`.
- S10 `internal/web/templates/login.html:10`, `internal/web/templates/change_password.html:8,17,26`, `internal/web/templates/users/users_form.html:7`, `internal/web/static/style.css:190` — password-eye room `padding-inline-end:2.6em` (×6 copies of the same magic value, one of them duplicated inline instead of using the `.pw-wrap` class rule).
- S11 `internal/web/static/style.css:101` — breakpoint `@media (max-width:1199px)` — 1199 is off-grid (minor; breakpoint boundaries are conventional, keep only if deliberate).
- S12 `internal/web/static/style.css:121-122` — `h2`/`h3` have no margin rules at all, so browser defaults (~17px/16px) set the section rhythm while `h1` has an explicit `margin:0 0 12px` (style.css:120).
- S13 `internal/web/static/style.css:147` vs templates — form widths are six different one-offs instead of one scale: default `.form` 480px; `products/products.html:3` 600px; `products/product_form.html:6` and `promos/promo_form.html:6` 640px; `audit/audit_list.html:4`, `audit/audit_smart.html:4`, `reports/reports_page.html:15`, `reports/shifts_monitor.html:4`, `attendance/attendance_list.html:4`, `settings/settings_page.html:23` 700px; `vendors/vendors_purchase_form.html:3` 1210px; `sales/sale_print.html:4` 800px.
- S14 `internal/web/static/style.css:183,212,238,245` + `internal/web/templates/hub.html:24` — sibling cards do not share one padding: auth-card 24px, totals-card 16px 20px, summary-box 16px 20px, hub card 20px 12px, hub-latest 12px.
- S15 `internal/web/static/style.css:215` — `.totals-card{margin:12px 0 96px}` — a 96px dead gap above the sticky actions bar; the clearance is functional but the value is a spacing smell (use the bar's own height, not a magic margin).
- S16 `internal/web/templates/hub.html:9` — search dropdown `max-height:220px` — 220 is not a multiple of 4.
- S17 `internal/web/templates/audit/audit_list.html:5`, `internal/web/templates/audit/audit_smart.html:5`, `internal/web/templates/reports/reports_page.html:16`, `internal/web/templates/reports/shifts_monitor.html:5`, `internal/web/templates/attendance/attendance_list.html:5`, `internal/web/templates/settings/settings_page.html:25,31` — the same one-off inline row `display:flex;gap:8px;…` repeated ×7 instead of one class.
- S18 `internal/web/static/style.css:201,208,212,237` — sibling grids use different gaps for the same job: `.pos-meta` 12px, `.pos-pay` 12px, `.summary` 12px, but `.totals-card` `gap:12px 20px`.

## 2. Color — 10 signs

- C1 `internal/web/templates/hub.html:157` — chip top border raw hex `#2563eb` (blue) — hue coding + raw hex outside the tokens.
- C2 `internal/web/templates/hub.html:158` — chip top border raw hex `#059669` (green).
- C3 `internal/web/templates/hub.html:159` — chip top border raw hex `#d97706` (amber) — a second orange next to the token accent `#b45309`; two oranges on one screen.
- C4 `internal/web/templates/hub.html:160` — chip top border raw hex `#7c3aed` (purple) — the classic slop hue, coding the Reports section.
- C5 `internal/web/templates/hub.html:161` — chip top border raw hex `#475569` (slate) — five hues coding five sections, so nothing stands out; this is the single biggest color sign in the app.
- C6 `internal/web/static/style.css:176-177` — `.btn-danger` hardcodes `#991b1b` / `#fca5a5` / `#fef2f2` instead of the existing `var(--err-text)` / `var(--err-border)` / `var(--err-bg)` tokens.
- C7 `internal/web/static/style.css:263` — dark-mode zebra row hardcodes `#1f1f23` instead of a token (light mode uses `var(--surface-muted)` on the same rule, style.css:262).
- C8 `internal/web/static/style.css:106,220,269` — the one accent marks three different things at once on the same screens: active nav link, net total (`.totals-value.net`), and `.state-new`.
- C9 `internal/web/templates/hub.html:52,63,74,88` — the hub can stack four tinted alert banners at once (shift prompt `ok`, low-stock `warn`, inventory `warn`, payables `warn`) above the bells — color spread over the chrome on first paint.
- C10 `internal/web/static/style.css:132-139,267-269` — semantic hues are individually fine (ok/err/warn tints + `state-yes`/`state-no`/`state-new` + `evidence-badge` red) but together with C1–C5 one screen carries nine or more hues; the moments (see Direction) should carry color, not the chrome.
- Checked and clean (not signs): no hue gradients, no gradient text, no glows, no colored shadows, no radial washes or blobs anywhere in CSS or templates (grep for `gradient|glow|drop-shadow|text-shadow` — zero hits); shadows are neutral `0 1px 2px rgba(0,0,0,.06)` light / `none` dark; accent contrast is documented in the style.css header (light `#b45309` as text 5.02:1, dark `#fb923c` ~7.5:1).

## 3. Icons — 3 signs

- I1 `internal/web/templates/hub.html:165-246` — one icon stands for many different destinations, so icons stop distinguishing: `icon-banknote` ×5 (النقدية والدرج :167, المستحقات :180, ديون المناديب, تقرير طرق الدفع, المصروفات), `icon-chart` ×3 (التقارير, تحليل الربح, لوحة تحكم المدير), `icon-undo` ×3 (التحويلات, المرتجعات, تحليل المرتجعات), `icon-search` ×3 (مراقبة الشيفتات, التدقيق, + audit), `icon-clock` ×2 (الشيفت :165, حالة الشيفت :166 — same icon, same page, two cards), `icon-box` ×2 (المنتجات :171, المخزون :172), `icon-users` ×2 (العملاء, تقرير العملاء), `icon-gear` ×2 (مناطق التوصيل, الإعدادات).
- I2 `internal/web/templates/products/products.html:8`, `internal/web/templates/notifications/notifications_manage.html:4` — ASCII `+` typed into button text (`+ منتج جديد`, `+ إنشاء تنبيه`) instead of the existing `icon-plus` (`icons.html`, line-icon set).
- I3 `internal/web/templates/layout.html:22-24`, `internal/web/templates/hub.html:91-100`, `internal/web/templates/layout.html:45` — the same bell is rendered three different ways (topbar link with count, hub bells row, nav inline count); one bell component should serve all three.
- Checked and clean (not signs): one line-icon set for the whole UI (`icons.html`, all 18px, stroke 1.5, `currentColor`, no CDN); zero emoji anywhere in templates or CSS (verified by full scan — 0 hits); `.card-icon` uses the muted text role consistently (style.css:253).

## 4. Copy — 13 signs

- P1 `internal/web/templates/audit/audit_list.html:14-15`, `internal/web/templates/audit/audit_smart.html:3`, `internal/web/templates/settings/settings_page.html:77` — `المراقبة الذكية` / `تقارير التدقيق الذكية` / `عتبات المراقبة الذكية` / `تشغيل المراقبة الذكية الآن` — "smart" is an unverified AI-ish claim for rule-based thresholds; nothing here discloses or demonstrates AI.
- P2 `internal/web/templates/layout.html:47` — `تنبيه عمليات فوري` — "فوري" (instant) over a 5-second poll; the banner is not instant.
- P3 `internal/web/templates/login.html:20` — the hint quotes a browser prompt verbatim («هل تريد الخروج من البرنامج؟») that browsers do not show verbatim; `layout.html`'s own comment admits browsers show their own generic text — the quoted wording is a claim the UI cannot keep.
- P4 `internal/web/templates/login.html:19` — `يوجد حساب مدير افتراضي — غيّر كلمة السر عند أول دخول` — advertises the existence of a default admin account to anyone who reaches the login screen.
- P5 `internal/web/templates/settings/settings_page.html:22` — the zone name is written `«ناجي حمادي»`, but the live delivery zone is `«نجع حمادي»` (نجع, not ناجي) — wrong name in copy; the same line hardcodes zone data (`برسوم 0 … لا تُعاد إلى 20 أبداً`) that belongs in data, not in a hint.
- P6 `internal/web/templates/sales/sales.html:79-80`, `internal/web/templates/sales/invoices.html:12,16`, `internal/web/templates/sales/sale_detail.html:6-7`, `internal/web/templates/sales/sale_print.html:7` — raw Latin enum values rendered in Arabic tables and print: `retail`, `Cash` (visible in `screenshots/02-sales.png`: `Cash`, `retail`, `admin` in the invoices table) — the form labels say قطاعي/كاش but the table shows the stored Latin value.
- P7 `internal/web/templates/sales/sales.html:67` — `حفظ الفاتورة (F3)` — the keyboard shortcut is typed into the label instead of a keycap (see also D2).
- P8 `internal/web/templates/vendors/vendors_purchase_form.html:17,24,31,38,45`, `internal/web/templates/sales/sales.html:36`, `internal/web/templates/hub.html:99` — wordy placeholders/options: `— اكتب اسم الصنف —` (×5), `— اختر منتجًا —`, hub search `ابحث عن شاشة... مثال: المخزون` (placeholder + `...` + an example inside the placeholder).
- P9 `internal/web/templates/settings/settings_page.html:71,73` — Latin inside Arabic labels: `وقت النسخة اليومية (HH:MM — …)` and `الاحتفاظ بآخر N نسخة`.
- P10 `internal/web/templates/hub.html:34` vs `internal/web/templates/products/product_form.html:19`, `internal/web/templates/promos/promo_form.html:26-27` — two date orders on one product: the live hub clock shows `DD/MM/YYYY` (`26/11/2026`) while form placeholders use `YYYY-MM-DD`.
- P11 `internal/web/templates/hub.html:152-155` — three different empty states in one stat row: drawer shows `—`, pending orders shows `غير متصل`, invoice counts show `0.00`/`0` — pick one empty-state language.
- P12 `internal/web/templates/hub.html:63,147-149` — the low-stock count can appear twice on the same hub render (dismissible alert + persistent strip); the file's own comment says the sentence was de-duplicated, but the number still shows in both places.
- P13 `internal/web/templates/notifications/notifications_manage.html:9`, `internal/web/templates/notifications/notifications_form.html:10` — the audience renders raw Latin (`{{.Audience}}`, placeholder `all`) with no Arabic mapping, unlike Type/Status on the same table which are mapped.
- Checked and clean (not signs): no greeting headline (`h1` is `الرئيسية` + hint `اختر شاشة من البطاقات أدناه`); zero `!` in visible Arabic copy; zero hype words (`supercharge`, `seamless`, `unlock`, `magic`, `AI-powered` — no hits); zero trailing periods on labels/buttons (the one trailing period found, `settings/settings_page.html:86`, is inside a multi-sentence warning paragraph, which keeps its periods); the login sync line (`login.html:21`, `الفواتير تُحفظ محليًا فقط — المزامنة غير مفعلة بعد`) is TRUE per the record and must NOT be deleted until the push is real and verified live.

## 5. Type — 8 signs

- T1 37× `<b>` / `<strong>` in 18 files — browser-default 700 weight against the system's 400/500/600 rule (`customers/customers_detail.html:4`, `customers/customers_statement.html:41-43`, `vendors/vendors_ledger.html:8`, `vendors/vendors_detail.html:12`, `vendors/vendors_purchase_detail.html:27-28`, `shifts/shifts.html:5,27`, `shifts/shifts_detail.html:20`, `returns/returns_analysis.html:10`, `dailyclose/dailyclose.html:21`, `sales/sale_detail.html:5,10,34-41`, `sales/sale_print.html:26,34`, `products/product_detail.html:9`, `stocktake/stocktake_detail.html:5`, `notifications/notifications_inbox.html:11`, `attendance/attendance_list.html:20`, `lock/lock.html:20`, `lock/autolock_settings.html:8`, `hub.html:51`); heaviest on the money screens — `sales/sales.html:59-62` totals and `sales/sale_detail.html:34-41` (8×).
- T2 `internal/web/templates/hub.html:9` — `.hub-sell{font-weight:700}` — the primary sell button is 700 while every other button is 600.
- T3 `internal/web/static/style.css:121-122` — hierarchy by weight is inverted: `h2` is 500 at 20px while the smaller `h3` is 600 at 16px.
- T4 `internal/web/templates/hub.html:11` — `.hub-chip` is 15px while buttons are 16px and nav is 14px — a one-off size between the two scale steps.
- T5 `internal/web/templates/sales/sales.html:59-62` vs `internal/web/templates/sales/sales.html:301-302` — two money presentations on one screen: totals show `0.00 ج.م` (suffixed, via `fmt()` at sales.html:278) while cart price/discount inputs show bare `12.50` with no suffix.
- T6 `internal/money/money.go:149` (`FormatEGP`: `"%d.%02d ج.م"`) — no thousands separators anywhere, so large sums read as digit runs (`5045.00 ج.م` in `screenshots/01-hub.png`); server and JS formats agree on 2 decimals + suffix, but grouping is absent in both.
- T7 `internal/web/templates/vendors/vendors_purchase_form.html:18-19` — qty placeholder `2.5` next to money placeholder `12.50` in the same table: quantities trim trailing zeros (up to 3dp, `money.go:157`) while money always shows 2dp — two decimal conventions side by side with no visual distinction.
- T8 `internal/web/static/style.css:49` — the whole UI is `system-ui,"Segoe UI",Tahoma,Arial,sans-serif` with no chosen Arabic-first family; Arabic falls back to the OS default. Constraint noted, not a demand: $0 cost and no-CDN rules forbid a paid/hosted font; if a family is ever chosen it must cover Arabic and be self-hosted.
- Checked and clean (not signs): no italic anywhere; no uppercase tracked labels anywhere; numbers use `tabular-nums` on `body` and mono `.num` (style.css:52,125-129); one money format server-side (`egp`, `server.go:46`).

## 6. Layout — 10 signs

- L1 `internal/web/templates/reports/reports_dashboard.html:4-6` — eight manager stats crammed into one `<p>` separated by `|`, then six same-width tables stacked with no hierarchy and no stat cards; the tables also lack `<thead>`/`<tbody>`.
- L2 `internal/web/templates/hub.html:148-155,163-247` — equal cards side by side, each with the same layout: 4 identical `.summary-box`es, then ~30 identical hub cards in an auto-fill grid — the template look; no wide/narrow rhythm, no main element.
- L3 10 forms use `class="form inline"` but CSS defines no `.inline` rule, so they render as 480px column forms where inline was intended: `customers/customers_detail.html:48`, `customers/customers_list.html:7`, `vendors/vendors_list.html:25`, `payables/payables_list.html:22,29`, `courier/courier_list.html:24`, `shifts/shifts.html:31,38,44,53`.
- L4 `internal/web/templates/sales/sales.html:304` — the cart delete button is `class="btn-small"` WITHOUT `.btn`; `.btn-small` (style.css:180) only sets padding/size, so the button renders with native unstyled browser chrome (no white face, no border) unlike every other button.
- L5 `internal/web/templates/hub.html:52,63,74,88` — up to four alert banners stack above the content on hub load (shift prompt, low-stock, inventory, payables); they compete with the page title and with each other.
- L6 `internal/web/templates/layout.html:32-46` — 16 nav links in one ungrouped row; at ≤1199px it wraps to a second line with no section labels, and at some widths items scroll off-screen with no affordance (see `screenshots/01-hub.png`, nav cut at the right edge).
- L7 `internal/web/static/style.css:262-264` — zebra striping and hover use the same color (`tbody tr:nth-child(even)` and `tbody tr:hover` are both `var(--surface-muted)`), so hovering an even row shows no change at all.
- L8 `internal/web/templates/hub.html:99-155` — reading order on the hub buries the primary action: search → sell button → stats → chips → cards → latest invoices; the one primary action sits mid-page instead of first.
- L9 `internal/web/templates/sales/sale_print.html:4-6` — the print view is a second, inline-styled layout (centered `h1`/`p`, `max-width:800px` inline); acceptable for print only, but it is the only other centered layout in the app.
- L10 `internal/web/templates/notifications/notifications_manage.html:5` — table built with bare `<tr><th>` rows, no `<thead>`/`<tbody>`, unlike the majority of tables in the app.

## 7. Details — 8 signs

- D1 `internal/web/static/style.css:106` — the active nav state is triple-marked (accent text + muted background + 2px accent outline); the token says a small surface step with a hairline highlight.
- D2 `internal/web/templates/sales/sales.html:67,516-517` — shortcuts are not keycaps: `حفظ الفاتورة (F3)` types `(F3)` into the label, and F1 (clear cart) has no visible label at all — it exists only in JS and in the clear button's `title` attribute.
- D3 12× native `confirm()` dialogs (unstyled browser chrome, inconsistent with the quiet UI): `customers/customers_detail.html:9`, `vendors/vendors_detail.html:16`, `payables/payables_list.html:29`, `transfers/transfers_list.html:25`, `courier/courier_list.html:36`, `shifts/shifts.html:31`, `sales/sale_detail.html:69`, `returns/returns.html:38`, `expenses/expenses.html:38`, `stocktake/stocktake_detail.html:46`, `sales/sales.html:57` (below-cost inline confirm).
- D4 `internal/web/static/style.css:160,170` — two border weights for the same control family: `.btn` 1px vs `.btn-primary` 2px; the primary reads as primary through border thickness, not through the token system.
- D5 `internal/web/static/style.css:231-235` — the live clock is dressed as a control (border, radius 8, padded box, mono) but is not interactive; a non-control should not wear control chrome.
- D6 `internal/web/static/style.css:192-195` — the password eye button is `padding:4px; line-height:0` inside the field, so its touch target is ~26px, below the 44px minimum, while every other button is 44px+.
- D7 `internal/web/templates/sales/sales.html:63` — `#promo-box` is an empty `.hint` element that always reserves a full-width row inside the totals card, even when the cart is empty and it renders nothing.
- D8 `internal/web/templates/sales/sales.html:301`, `internal/web/templates/sales/sale_print.html:13` — the `≈` approximate-price marker exists only as a `title` tooltip (and a bare prefix in print) with no visible legend anywhere explaining what it means.
- Checked and clean (not signs): nested radii are mostly correct (controls 8, cards 12, panels 12–16; dropdown item radius 4 inside radius-8 with 4px padding is exact nested math, `hub.html:5-9`); card hover is a quiet border-color step (style.css:252); `:focus-visible` is a 2px accent outline everywhere (style.css:164); counts are quiet mono text, never glowing pills (style.css:83-87).

## 8. Visuals — 5 signs

- V1 No visual moment exists anywhere in the app: the manager dashboard is six plain tables (`reports/reports_dashboard.html`), the hub's richest element is a row of numbers, and there is no hero, empty-state, or onboarding visual at all. Per the skill, app screens mostly do not need generated images — the moment should come from the product itself (see Direction: the live totals card and the receipt line).
- V2 No product photos, avatars, or images of any kind in the UI; products have no images, so the shop's world (shelves, goods, scale) has no visual anchor on screen.
- V3 `internal/web/templates/layout.html:17` — the logo is the text wordmark `كاشير بلس` alone, no mark. Acceptable per unslop (wordmark alone is fine), listed only so the fix pass does not invent a gradient/sparkle tile for it.
- V4 Screenshots are stale — all 13 predate the current templates, so none of them shows what the app looks like now:
  - `screenshots/01-login.png` (2026-11-25 13:43) — CURRENT: `login.html` unchanged since; matches. Note: its hint lines render centered, but current CSS sets no centering on `.hint` — re-shoot to confirm.
  - `screenshots/01-hub.png` (2026-11-26 08:51) and `screenshots/02-sales.png` (2026-11-26 08:50) — LEAST STALE, but predate `hub.html` (2026-11-26 23:23), `layout.html` (2026-11-27 09:19) and `style.css` (2026-11-27 23:06).
  - `screenshots/02-hub.png`, `03-sales.png`, `04-products.png`, `05-change-password.png`, `06-promotions.png`, `07-orders.png`, `08-lock.png`, `09-autolock-settings.png`, `10-settings.png`, `11-shifts.png`, `12-users.png`, `13-notifications-manage.png` (all 2026-11-25) — STALE: predate the 2026-11-26/27/28 edits, including the expiry fields now in the product, promo and purchase forms (`promo_form.html`, `product_form.html`, `vendors_purchase_form.html`, all 2026-11-28).
  - Coverage gaps: two hub shots (`01-hub`, `02-hub`) and two sales shots (`02-sales`, `03-sales`) duplicate each other, while the dashboard, daily close, returns, expenses, stocktake and audit screens have no screenshot at all.
  - Retake is owed after this pass (jony's 2026-11-25 order: retake the broken screenshots properly after unslop).
- V5 What the two freshest screenshots do show: `01-hub.png` — the nav row is cut off at the right edge (overflow, see L6); `02-sales.png` — Latin `Cash` / `retail` / `admin` inside the Arabic invoices table (see P6).

## 9. Motion — 0 signs

- M1 No `animate-pulse`, `animate-ping`, `@keyframes`, `transition-all`, `hover:scale`, bouncy springs, shimmer, or floating/parallax elements anywhere in CSS or templates (grep — zero hits).
- M2 Transitions are already named and tokenised: buttons `transition:background-color,opacity,border-color,color 150ms var(--ease)` and cards `transition:border-color,background-color 150ms var(--ease)`, with one easing curve `--ease:cubic-bezier(0.22,1,0.36,1)` (style.css:40,162,251) — matches the tokens exactly.
- M3 The only repeating motion is live data, and it stays: the hub clock ticks every 1s (`hub.html:262-271` — a live clock explains itself) and the orders bell polls every 5s (`layout.html:147-161` — live counts, not decoration).
- M4 No entrance animation exists at all — nothing to remove; do not add one.

## Hard-constraint compliance check

- Calm colours / no emoji / no glow / no gradient / 4px grid: the palette, emoji, glow and gradient rules are already met in `style.css` (see §2 clean list); the 4px grid is NOT yet met — see S1–S18, which are the fix list for it.
- Centered field text (jony's UI rule, 2026-11-27): COMPLIANT and must NOT change — `style.css:185` centers text in all text-like inputs, selects and textareas; no template overrides input text alignment (the only `text-align:center` in templates is on the print view's `h1`/`p`, `sale_print.html:5-6`, not on fields).
- RTL Arabic first: COMPLIANT — `dir="rtl"` on `<html>` (`layout.html:7`); numbers, prices and phone numbers stay LTR via `.num` spans and 11 `dir="ltr"` inputs (phone, barcode, paths, `HH:MM`, money thresholds). Minor: zone-fee inputs are `dir="ltr"` but their values contain the Arabic suffix `ج.م` (`settings/settings_page.html:27,33`).
- No invented data: COMPLIANT — every figure comes from the store; no ratings, old prices, discounts, delivery dates or sold counts are fabricated. The only invented-looking text is the quoted browser prompt (P3) and the "smart"/"instant" labels (P1, P2), which are claims, not data.
- Keep all features, content and section order: no finding in this audit asks to remove or reorder a feature or section.

## Direction

- Product: The daily till for an Egyptian hypermarket — the screen the cashier and the manager live on from opening the shift to closing the day.
- Character: exact, patient, shop-floor.
- World: The shop floor at closing — the drawer, the receipt roll, the weighing scale, the shelf edge.
- Moments: The live sales totals card on the POS screen, with the net figure in the one accent; and the receipt line — invoice number, total, method — the strip that closes every sale.
- Signature: The receipt line — one mono line (`فاتورة 1 — 45.00 ج.م — كاش`) repeated on the hub, the sales screen and the print view, the way a till tapes its record.

## Token plan

Keep the current calm zinc + orange direction (already the PyQt-approved direction jony chose after rejecting cream/brown; the theme verdict with jony is still open, so this plan changes no theme — it only tokenises what exists and removes the one-offs).

- Neutral ramp (zinc, as built; light): page `#f5f5f5`, card `#ffffff`, raised `#fafafa`, hairline `#e5e5e5`, strong border `#d4d4d8`. Dark: page `#09090b`, card `#18181b`, raised `#27272a`, hairline `#27272a`, strong border `#3f3f46`. Add the two missing tokens instead of hardcoding: `--zebra-dark: #1f1f23` (replaces style.css:263) and danger as vars (replaces style.css:176-177). Tint stays grey — the world shows in the accent and the moments, not in the surfaces.
- Three text roles (as built): primary `#171717` / `#fafafa`, secondary `#52525b` / `#d4d4d8`, muted `#71717a` / `#a1a1aa`. Muted is meta/captions only; body text uses primary or secondary.
- One accent: orange `#b45309` light / `#fb923c` dark. Contrast as documented in the style.css header: light accent-as-text 5.02:1 (hover `#8f4406` 7.01:1); dark accent ~7.5:1; white text on light accent is NOT used — buttons stay white-faced with dark text and a 2px accent outline for the primary only. Remove the second orange `#d97706` and the four other chip hues (C1–C5); sections are told apart by label and position, not by color.
- Radii scale: keycap/tag 4, control/input/button 8, card 12, panel 16. Nested: inner = outer − padding, never below 4. (Current 8/12 already matches; the fix is to delete the 3px chip border and the 4px item radius where it breaks the math.)
- Spacing scale (4px grid): 4, 8, 12, 16, 20, 24, 32, 48, 64. Inside a control 4–12; between related rows 2–8; between groups 12–24; between sections 32–64; page edges 20–32 (current `main` padding 20 is kept; `max-width` becomes 1440, on-grid, per the tokens). Row heights: nav 32–36, buttons 44–48, POS add-row inputs 48. Replace every em-based width (31em / 7.7em / 26em / 3.9em / 2.6em) and every off-grid px value (1250, 1210, 1199, 220, 6, 3) with a scale step or a named class.
- Type scale (as built, minus the outliers): meta 12, secondary 13–14, body/nav 14–16, page title 28, card figures 28, weights 400/500/600 only (delete all 700: T1, T2). One family (system stack, Arabic fallback) + mono for figures/meta only.
- Motion tokens (as built, keep): one easing `cubic-bezier(0.22,1,0.36,1)`; hover/press 120–180ms, named properties only.
- What this plan deliberately does NOT do: no new palette, no new font, no cream/brown revival, no purple/blue anything, no gradient, no glow, no emoji, no new sections, no reordering — the theme verdict stays with jony.

## Counts by pass

| Pass | Signs |
|---|---:|
| 1. Spacing | 18 |
| 2. Color | 10 |
| 3. Icons | 3 |
| 4. Copy | 13 |
| 5. Type | 8 |
| 6. Layout | 10 |
| 7. Details | 8 |
| 8. Visuals | 5 |
| 9. Motion | 0 |
| **Total** | **75** |

## Notes for the fix pass (not findings)

- The fix pass should work in the skill's order (spacing → color → icons → copy → type → layout → details → visuals → motion) and keep the direction above; the biggest visible wins are the chip hues (C1–C5), the inline-style cleanup (S6–S10, S13, S17), the 700-weight removal (T1–T2), the Latin enums (P6) and the dead `.form.inline` class (L3) plus the unstyled cart delete button (L4).
- Screenshot retake after the fix: hub, sales, login (confirm `.hint` centering), products, promotions, orders, lock, autolock-settings, settings, shifts, users, notifications-manage — plus first-time shots of the dashboard, daily close, returns, expenses, stocktake and audit screens; drop the duplicate `02-hub` / `03-sales` coverage.
- Open with jony (not decided by this audit): the theme verdict; whether thousands separators belong in `FormatEGP`; whether `المراقبة الذكية` is renamed or the feature is actually AI-backed.
