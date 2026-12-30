"use strict";

/* Dropdown yang bisa dicari dengan mengetik, dan isian tanggal cepat.

   Elemen asli (<select> dan <input type="date">) tetap ada di form dan tetap
   memegang nilainya, hanya disembunyikan. Skrip lain cukup memakai .value,
   .disabled, .focus(), dan event change seperti biasa. */

const Fields = (() => {
  const SVG = "http://www.w3.org/2000/svg";

  function icon(name) {
    const svg = document.createElementNS(SVG, "svg");
    svg.setAttribute("class", "icon");
    svg.setAttribute("aria-hidden", "true");
    const use = document.createElementNS(SVG, "use");
    use.setAttribute("href", document.documentElement.dataset.icons + "#" + name);
    svg.append(use);
    return svg;
  }

  // Menangkap elemen.value = "..." dari skrip lain, yang tidak memicu event.
  function onValueSet(element, callback) {
    const { get, set } = Object.getOwnPropertyDescriptor(Object.getPrototypeOf(element), "value");
    Object.defineProperty(element, "value", {
      configurable: true,
      get() { return get.call(this); },
      set(value) { set.call(this, value); callback(); },
    });
  }

  function announce(element) {
    element.dispatchEvent(new Event("input", { bubbles: true }));
    element.dispatchEvent(new Event("change", { bubbles: true }));
  }

  // Isian yang terlihat menggantikan elemen asli di layar.
  function standIn(native, className) {
    const input = document.createElement("input");
    input.type = "text";
    input.className = native.className;
    input.autocomplete = "off";
    input.spellcheck = false;
    for (const name of ["form", "list", "aria-label", "placeholder"]) {
      if (native.hasAttribute(name)) input.setAttribute(name, native.getAttribute(name));
    }
    const box = document.createElement("span");
    box.className = className;
    native.before(box);
    box.append(input, native);
    native.hidden = true;
    native.focus = (options) => input.focus(options);

    // Ketikan di isian pengganti bukan perubahan data; yang dilaporkan elemen asli.
    for (const type of ["input", "change"]) input.addEventListener(type, (event) => event.stopPropagation());

    const mirror = () => {
      input.disabled = native.disabled;
      input.readOnly = Boolean(native.readOnly);
      input.classList.toggle("autofilled", native.classList.contains("autofilled"));
      if (native.hasAttribute("aria-invalid")) input.setAttribute("aria-invalid", native.getAttribute("aria-invalid"));
      if (native.required) input.setAttribute("aria-required", "true");
    };
    mirror();
    return { input, box, mirror };
  }

  function watch(native, options, callback) {
    new MutationObserver(callback).observe(native, {
      attributes: true, attributeFilter: ["disabled", "readonly", "aria-invalid", "class"], ...options,
    });
    native.form?.addEventListener("reset", () => setTimeout(callback, 0));
  }

  /* ---------- Pencarian ---------- */

  const fold = (text) => text.normalize("NFD").replace(/[\u0300-\u036f]/g, "")
    .toLowerCase().replace(/[^a-z0-9]+/g, " ").trim();

  // Kata yang ada di hampir semua nama dinas tidak ikut dihitung sebagai singkatan,
  // jadi "esdm" menemukan Dinas Energi dan Sumber Daya Mineral Provinsi Lampung.
  const COMMON = new Set(["dan", "dinas", "badan", "provinsi", "lampung"]);

  // Jumlah huruf yang salah antara ketikan dan awal sebuah kata.
  function typos(term, word) {
    let row = Array.from({ length: word.length + 1 }, (_, j) => j);
    for (let i = 1; i <= term.length; i++) {
      const next = [i];
      for (let j = 1; j <= word.length; j++) {
        next[j] = Math.min(row[j] + 1, next[j - 1] + 1, row[j - 1] + (term[i - 1] === word[j - 1] ? 0 : 1));
      }
      row = next;
    }
    return Math.min(...row);
  }

  // Skor kecil lebih cocok; -1 berarti tidak cocok.
  function score(item, query) {
    const { key, words, initials } = item;
    if (key.startsWith(query)) return 0;
    const terms = query.split(" ");
    if (terms.every((term) => words.some((word) => word.startsWith(term)))) return 1;
    if (query.length > 1 && initials.startsWith(query.replaceAll(" ", ""))) return 2;
    if (terms.every((term) => key.includes(term))) return 3;
    return -1;
  }

  function search(items, text) {
    const query = fold(text);
    if (!query) return items;
    const named = items.filter((item) => item.value !== "");
    const found = named.map((item) => [score(item, query), item]).filter(([s]) => s >= 0);
    // Bila sama cocok, nama yang lebih ringkas didahulukan: "kesehatan" menemukan Dinas
    // Kesehatan sebelum Dinas Peternakan dan Kesehatan Hewan.
    const shorter = (a, b) => a.initials.length - b.initials.length;
    if (found.length) return found.sort((a, b) => a[0] - b[0] || shorter(a[1], b[1])).map(([, item]) => item);
    // Tidak ada yang cocok: anggap salah ketik satu huruf (dua untuk kata panjang).
    return named.sort(shorter).filter((item) => query.split(" ").every((term) =>
      term.length >= 4 && item.words.some((word) => typos(term, word) <= (term.length >= 8 ? 2 : 1))));
  }

  // Menebalkan bagian yang cocok.
  function label(item, text) {
    const nodes = [];
    const terms = fold(text).split(" ").filter(Boolean).sort((a, b) => b.length - a.length);
    const lower = item.text.toLowerCase();
    let at = 0;
    while (at < item.text.length) {
      const hits = terms.map((term) => [lower.indexOf(term, at), term.length]).filter(([i]) => i >= 0);
      if (!hits.length) break;
      const [start, length] = hits.reduce((a, b) => (b[0] < a[0] ? b : a));
      const mark = document.createElement("mark");
      mark.textContent = item.text.slice(start, start + length);
      nodes.push(item.text.slice(at, start), mark);
      at = start + length;
    }
    return [...nodes, item.text.slice(at)];
  }

  /* ---------- Dropdown ---------- */

  const list = document.createElement("ul");
  list.id = "combo-list";
  list.className = "suggestions combo-list";
  list.setAttribute("role", "listbox");
  list.hidden = true;

  const touch = matchMedia("(pointer: coarse)");
  let open = null; // dropdown yang sedang terbuka
  let shown = [];
  let active = -1;

  function place() {
    if (!open) return;
    const box = open.input.getBoundingClientRect();
    const below = innerHeight - box.bottom - 12;
    const above = box.top - 12;
    const up = below < 220 && above > below;
    list.style.minWidth = box.width + "px";
    list.style.maxHeight = Math.max(120, Math.min(320, up ? above : below)) + "px";
    list.style.left = Math.max(8, Math.min(box.left, innerWidth - list.offsetWidth - 8)) + "px";
    list.style.top = (up ? box.top - list.offsetHeight - 4 : box.bottom + 4) + "px";
  }

  function setActive(index) {
    active = index;
    [...list.children].forEach((item, i) => item.classList.toggle("active", i === index));
    const item = index >= 0 ? list.children[index] : null;
    item?.scrollIntoView({ block: "nearest" });
    if (item) open.input.setAttribute("aria-activedescendant", item.id);
    else open.input.removeAttribute("aria-activedescendant");
  }

  function close() {
    if (!open) return;
    open.input.setAttribute("aria-expanded", "false");
    open.input.removeAttribute("aria-activedescendant");
    open = null;
    active = -1;
    list.hidden = true;
  }

  function show(combo) {
    if (combo.input.disabled) return;
    if (open !== combo) close();
    open = combo;
    const typed = combo.dirty ? combo.input.value : "";
    const items = [...combo.select.options].filter((o) => !o.disabled).map((o) => {
      const words = fold(o.text).split(" ").filter(Boolean);
      return {
        value: o.value, text: o.text, key: words.join(" "), words,
        initials: words.filter((word) => !COMMON.has(word)).map((word) => word[0]).join(""),
      };
    });
    shown = search(items, typed);
    list.replaceChildren(...shown.map((item, i) => {
      const row = document.createElement("li");
      row.id = "combo-option-" + i;
      row.setAttribute("role", "option");
      row.setAttribute("aria-selected", String(item.value === combo.select.value));
      row.append(...(item.text.trim() ? label(item, typed) : ["(kosong)"]));
      if (item.value === "") row.classList.add("blank");
      return row;
    }));
    if (!shown.length) {
      const row = document.createElement("li");
      row.className = "none";
      row.textContent = `Tidak ada pilihan yang cocok dengan "${combo.input.value.trim()}".`;
      list.append(row);
    }
    if (!list.isConnected) document.body.append(list);
    list.hidden = false;
    combo.input.setAttribute("aria-expanded", "true");
    place();
    // Saat mencari, hasil teratas langsung siap dipilih dengan Enter.
    const wanted = combo.dirty && !typed.trim() ? "" : combo.select.value;
    setActive(typed.trim() ? (shown.length ? 0 : -1) : shown.findIndex((item) => item.value === wanted));
  }

  function pick(combo, item) {
    const changed = combo.select.value !== item.value;
    combo.dirty = false;
    close();
    combo.select.value = item.value;
    if (changed) announce(combo.select);
  }

  // Meninggalkan isian: terima bila ketikannya jelas, selain itu kembali ke pilihan semula.
  function settle(combo) {
    if (combo.dirty) {
      const text = fold(combo.input.value);
      const blank = !text && [...combo.select.options].some((o) => o.value === "");
      const sure = shown.find((item) => item.key === text) || (shown.length === 1 ? shown[0] : null);
      if (blank) return pick(combo, { value: "" });
      if (text && sure) return pick(combo, sure);
    }
    combo.dirty = false;
    close();
    combo.sync();
  }

  list.addEventListener("mousedown", (event) => event.preventDefault());
  list.addEventListener("click", (event) => {
    const index = [...list.children].indexOf(event.target.closest("li"));
    if (open && shown[index]) pick(open, shown[index]);
  });
  addEventListener("resize", place);
  addEventListener("scroll", (event) => { if (event.target !== list) place(); }, true);

  function enhanceSelect(select) {
    const { input, box, mirror } = standIn(select, "combo");
    const combo = { select, input, dirty: false };
    input.setAttribute("role", "combobox");
    input.setAttribute("aria-autocomplete", "list");
    input.setAttribute("aria-expanded", "false");
    input.setAttribute("aria-controls", list.id);
    input.autocapitalize = "none";
    box.append(icon("chevron"));

    combo.sync = () => {
      mirror();
      if (combo.dirty) return;
      const chosen = select.selectedOptions[0];
      input.value = chosen && chosen.value !== "" ? chosen.text : "";
      input.title = input.value;
      const blank = [...select.options].find((o) => o.value === "");
      input.placeholder = blank?.text.trim() || (input.disabled ? "" : "Pilih atau ketik");
      // Di ponsel, pilihan yang sedikit tidak perlu memunculkan papan ketik.
      input.inputMode = touch.matches && select.options.length <= 8 ? "none" : "text";
    };
    combo.sync();
    onValueSet(select, combo.sync);
    watch(select, { childList: true }, combo.sync);

    input.addEventListener("focus", () => input.select());
    input.addEventListener("click", () => { if (open !== combo) { show(combo); input.select(); } });
    input.addEventListener("input", () => { combo.dirty = true; show(combo); });
    input.addEventListener("blur", () => settle(combo));
    input.addEventListener("keydown", (event) => {
      if (event.isComposing) return;
      const isOpen = open === combo;
      if (event.key === "ArrowDown" || event.key === "ArrowUp") {
        event.preventDefault();
        if (!isOpen) return show(combo);
        const step = event.key === "ArrowDown" ? 1 : -1;
        if (shown.length) setActive((active + step + shown.length) % shown.length);
      } else if (event.key === "Enter" && isOpen) {
        event.preventDefault();
        if (shown[active]) pick(combo, shown[active]);
        else event.stopPropagation(); // tidak ada yang cocok: tetap di isian ini
      } else if (event.key === "Tab" && isOpen && combo.dirty && shown[active] && input.value.trim()) {
        pick(combo, shown[active]);
      } else if (event.key === "Escape" && isOpen) {
        combo.dirty = false;
        close();
        combo.sync();
      }
    });
  }

  /* ---------- Tanggal ---------- */

  const MONTHS = ["jan", "feb", "mar", "apr", "mei", "jun", "jul", "agu", "sep", "okt", "nov", "des"];
  const two = (n) => String(n).padStart(2, "0");
  const iso = (d) => `${d.getFullYear()}-${two(d.getMonth() + 1)}-${two(d.getDate())}`;

  // Menerima 17082026, 170826, 17/8/2026, 17-8-26, 17/8, 17 Agustus 2026, 2026-08-17,
  // "hari ini", dan "kemarin". Mengembalikan 2026-08-17, atau "" bila bukan tanggal.
  function parseDate(text, today = new Date()) {
    const value = text.trim().toLowerCase();
    if (value === "hari ini") return iso(today);
    if (value === "kemarin") return iso(new Date(today.getFullYear(), today.getMonth(), today.getDate() - 1));
    let day, month, year;
    let m;
    if ((m = value.match(/^(\d{4})-(\d{1,2})-(\d{1,2})$/))) [, year, month, day] = m;
    else if ((m = value.match(/^(\d{2})(\d{2})(\d{4}|\d{2})$/))) [, day, month, year] = m;
    else if ((m = value.match(/^(\d{1,2})[\s/.\-](\d{1,2})(?:[\s/.\-](\d{4}|\d{2}))?$/))) [, day, month, year] = m;
    else if ((m = value.match(/^(\d{1,2})[\s.\-]+([a-z]{3})[a-z]*(?:[\s.\-]+(\d{4}|\d{2}))?$/))) {
      day = m[1];
      month = MONTHS.indexOf(m[2] === "ags" ? "agu" : m[2]) + 1;
      year = m[3];
    } else return "";
    year = year === undefined ? today.getFullYear() : Number(year) + (year.length === 2 ? 2000 : 0);
    const date = new Date(year, month - 1, day);
    const real = date.getFullYear() === year && date.getMonth() === month - 1 && date.getDate() === Number(day);
    return real && year >= 1900 && year < 2200 ? iso(date) : "";
  }

  const showDate = (value) => value.replace(/^(\d{4})-(\d{2})-(\d{2})$/, "$3/$2/$1");

  function addYears(value, years) {
    const [y, m, d] = value.split("-").map(Number);
    const date = new Date(y + years, m - 1, d);
    return iso(date.getMonth() === m - 1 ? date : new Date(y + years, m, 0)); // 29 Februari
  }

  // data-date="bebas" membolehkan tulisan selain tanggal, seperti pada masa berlaku.
  function enhanceDate(native) {
    const free = native.dataset.date === "bebas";
    const name = [...(native.closest("label")?.childNodes || [])].find((n) => n.nodeType === 3 && n.data.trim());
    native.type = "text"; // supaya nilai lama yang bukan tanggal baku tidak hilang
    const { input, box, mirror } = standIn(native, "datefield");
    if (!input.placeholder) input.placeholder = "hh/bb/tttt";
    if (name) input.setAttribute("aria-label", name.data.trim());
    if (!free) input.inputMode = touch.matches ? "numeric" : "text";

    const note = document.createElement("small");
    note.hidden = true;
    const picker = document.createElement("input");
    picker.type = "date";
    picker.tabIndex = -1;
    picker.dataset.enhanced = "";
    picker.setAttribute("aria-hidden", "true");
    if (native.hasAttribute("form")) picker.setAttribute("form", native.getAttribute("form"));
    const button = document.createElement("button");
    button.type = "button";
    button.tabIndex = -1;
    button.className = "ghost";
    button.setAttribute("aria-label", "Buka kalender");
    button.append(icon("calendar"));
    box.append(picker, button, note);

    let typing = false;
    const complain = (message) => {
      note.textContent = message;
      note.hidden = !message;
      input.toggleAttribute("data-problem", Boolean(message) && !free);
      input.setAttribute("aria-invalid", String(Boolean(message) && !free));
    };
    const sync = () => {
      mirror();
      if (typing) return;
      input.value = showDate(native.value);
      complain("");
      button.disabled = input.disabled || input.readOnly;
    };
    const store = (value) => {
      if (native.value === value) return;
      typing = true;
      native.value = value;
      announce(native);
      typing = false;
    };
    const check = () => {
      const text = input.value.trim();
      const value = parseDate(text);
      if (value) input.value = showDate(value);
      const unknown = text && !value && native.value !== native.dataset.lifetime;
      complain(!unknown ? "" : free
        ? "Bukan tanggal, jadi tidak ikut dihitung di halaman Masa berlaku."
        : "Tanggal tidak dikenali. Contoh: 17082026 atau 17/08/2026.");
    };

    onValueSet(native, sync);
    watch(native, {}, sync);
    sync();

    input.addEventListener("focus", () => { if (!input.readOnly) input.select(); });
    input.addEventListener("input", () => {
      complain("");
      const value = parseDate(input.value);
      store(value || (free ? input.value.trim() : ""));
      // Belum lengkap: jangan sampai tersimpan sebagai kosong tanpa disadari.
      if (!value && !free && input.value.trim()) input.toggleAttribute("data-problem", true);
    });
    input.addEventListener("blur", () => { if (!input.readOnly) check(); });
    input.addEventListener("keydown", (event) => {
      if (event.key === "Enter" && !input.readOnly) check();
      if ((event.key !== "ArrowUp" && event.key !== "ArrowDown") || input.readOnly) return;
      const value = parseDate(input.value);
      if (!value) return;
      event.preventDefault();
      const [y, m, d] = value.split("-").map(Number);
      const moved = iso(new Date(y, m - 1, d + (event.key === "ArrowUp" ? 1 : -1)));
      store(moved);
      input.value = showDate(moved);
    });

    button.addEventListener("mousedown", (event) => event.preventDefault());
    button.addEventListener("click", () => {
      picker.value = parseDate(native.value) || "";
      picker.showPicker();
    });
    picker.addEventListener("input", (event) => event.stopPropagation());
    picker.addEventListener("change", (event) => {
      event.stopPropagation();
      if (!picker.value) return;
      store(picker.value);
      sync();
      input.focus();
    });
  }

  function enhance(root = document) {
    for (const element of root.querySelectorAll("select, input[type=date], input[data-date]")) {
      if (element.dataset.enhanced !== undefined) continue;
      element.dataset.enhanced = "";
      if (element.tagName === "SELECT") enhanceSelect(element);
      else enhanceDate(element);
    }
  }

  enhance();
  return {
    enhance, icon, parseDate, showDate, addYears,
    // Isian tanggal pertama yang belum terbaca, atau null.
    problem: (root) => root.querySelector("input[data-problem]"),
    // Membuka daftar pilihan sebuah <select> yang sudah disempurnakan.
    open: (select) => select.parentElement.querySelector("input").click(),
  };
})();
