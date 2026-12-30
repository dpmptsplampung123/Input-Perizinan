"use strict";

const form = document.getElementById("permit");
const field = (name) => form.elements.namedItem(name);
const statusLine = document.getElementById("status");
const editId = Number(form.dataset.id); // 0 untuk input baru
const copied = Boolean(form.dataset.copied); // isian awal disalin dari data lain
const draftKey = "draf:" + form.dataset.user;
const sektorKey = "sektor:" + form.dataset.user;
const savedKey = "tersimpan:" + form.dataset.user;
const documents = JSON.parse(form.dataset.documents);
const COMPANY_FIELDS = [
  "nama_pengguna_layanan", "nib", "alamat", "pemilik_pengurus", "lokasi_usaha",
  "kbli", "jenis_usaha", "npwp", "telepon", "email",
];
// Yang dipertahankan oleh "Simpan, perusahaan sama".
const SAME_COMPANY = ["sektor", "kategori_perizinan", ...COMPANY_FIELDS];

// Penyimpanan peramban bisa dimatikan; draf lalu dilewati saja.
const storage = {
  get(key) { try { return localStorage.getItem(key); } catch { return null; } },
  set(key, value) { try { localStorage.setItem(key, value); } catch { /* diabaikan */ } },
  remove(key) { try { localStorage.removeItem(key); } catch { /* diabaikan */ } },
};

/* ---------- Data saran: diambil sekali, disaring di peramban ---------- */

const normalize = (text) => text.toLowerCase().replace(/\s+/g, " ").trim();
let values = {};
let companies = [];
let kbliDefaults = {};

async function loadSuggestions() {
  try {
    const response = await fetch("/api/saran");
    if (response.status === 401) return location.assign("/login");
    if (!response.ok) throw new Error();
    const data = await response.json();
    values = {};
    for (const [name, list] of Object.entries(data.fields)) {
      values[name] = list.map((value) => ({ value, key: normalize(value) }));
    }
    kbliDefaults = data.kbli;
    companies = data.companies.map((c) => ({
      data: c,
      nama: normalize(c.nama_pengguna_layanan),
      nib: normalize(c.nib),
    }));
  } catch {
    setStatus("Saran otomatis belum bisa dimuat. Form tetap bisa dipakai.", "error");
  }
}

// Skor kecil berarti lebih cocok. Urutan asli (paling sering dipakai) dipertahankan.
function score(key, query) {
  if (key.startsWith(query)) return 0;
  if (key.includes(" " + query)) return 1;
  if (key.includes(query)) return 2;
  return query.split(" ").every((word) => key.includes(word)) ? 3 : -1;
}

function rank(items, keyOf, query, limit = 8) {
  const buckets = [[], [], [], []];
  for (const item of items) {
    const s = score(keyOf(item), query);
    if (s >= 0 && buckets[s].length < limit) buckets[s].push(item);
    if (buckets[0].length === limit) break;
  }
  return buckets.flat().slice(0, limit);
}

function matches(input) {
  const query = normalize(input.value);
  if (!query) return [];
  if (input.dataset.suggest === "company") {
    const byName = input.name === "nama_pengguna_layanan";
    return rank(companies.filter((c) => (byName ? c.nama : c.nib)), (c) => (byName ? c.nama : c.nib), query)
      .map((c) => ({
        value: c.data[input.name],
        detail: byName ? c.data.nib : c.data.nama_pengguna_layanan,
        company: c.data,
      }));
  }
  return rank(values[input.name] || [], (v) => v.key, query)
    .filter((v) => v.key !== query)
    .map((v) => ({ value: v.value }));
}

/* ---------- Daftar saran ---------- */

const list = document.createElement("ul");
list.id = "suggestions";
list.className = "suggestions";
list.setAttribute("role", "listbox");
list.hidden = true;

let active = null;
let options = [];
let selected = -1;

function closeList() {
  list.hidden = true;
  options = [];
  selected = -1;
  if (active) {
    active.setAttribute("aria-expanded", "false");
    active.removeAttribute("aria-activedescendant");
  }
}

function openList(input) {
  active = input;
  options = matches(input);
  selected = -1;
  if (!options.length) return closeList();

  list.replaceChildren(...options.map((option, index) => {
    const item = document.createElement("li");
    item.id = "suggestion-" + index;
    item.setAttribute("role", "option");
    item.textContent = option.value;
    if (option.detail) {
      const detail = document.createElement("small");
      detail.textContent = option.detail;
      item.append(detail);
    }
    // mousedown dicegah agar fokus tidak lepas sebelum pilihan diterapkan.
    item.addEventListener("mousedown", (event) => {
      event.preventDefault();
      choose(index);
    });
    return item;
  }));
  input.parentElement.append(list);
  list.hidden = false;
  input.setAttribute("aria-expanded", "true");
}

function highlight(index) {
  selected = (index + options.length) % options.length;
  [...list.children].forEach((item, i) => item.setAttribute("aria-selected", i === selected));
  list.children[selected].scrollIntoView({ block: "nearest" });
  active.setAttribute("aria-activedescendant", "suggestion-" + selected);
}

function choose(index) {
  const option = options[index];
  if (!option) return;
  active.value = option.value;
  if (option.company) fillCompany(option.company, active.name);
  closeList();
  if (active.name === "kbli") fillFromKbli();
  if (active.name.startsWith("nomor_")) checkSimilar();
  onChange(active);
}

/* ---------- Isi otomatis data perusahaan ---------- */

const autofill = document.getElementById("autofill");
const filled = new Map(); // nama kolom -> nilai sebelum diisi otomatis

function fillCompany(company, source) {
  revertAutofill();
  for (const name of COMPANY_FIELDS) {
    const input = field(name);
    // Nama dan NIB harus selalu milik perusahaan yang sama, jadi ikut diganti.
    // Kolom lain hanya diisi bila masih kosong.
    const identity = name === "nama_pengguna_layanan" || name === "nib";
    if (name === source || !company[name] || input.value === company[name]) continue;
    if (input.value.trim() && !identity) continue;
    filled.set(name, input.value);
    input.value = company[name];
    input.classList.add("autofilled");
  }
  if (filled.size) {
    autofill.querySelector("span").textContent =
      `${filled.size} kolom terisi dari input terakhir ${company.nama_pengguna_layanan}. Periksa sebelum menyimpan.`;
    autofill.hidden = false;
  }
  updateHints();
}

function forgetAutofill() {
  for (const name of filled.keys()) field(name).classList.remove("autofilled");
  filled.clear();
  autofill.hidden = true;
}

function revertAutofill() {
  for (const [name, previous] of filled) field(name).value = previous;
  forgetAutofill();
}

document.getElementById("undo-autofill").addEventListener("click", () => {
  revertAutofill();
  updateHints();
  saveDraft();
});

// KBLI yang pernah dipakai biasanya berpasangan dengan jenis usaha dan risiko yang sama.
function fillFromKbli() {
  const usual = kbliDefaults[field("kbli").value.trim()];
  if (!usual) return;
  let count = 0;
  for (const name of ["jenis_usaha", "resiko"]) {
    const input = field(name);
    if (!usual[name] || input.value.trim()) continue;
    filled.set(name, input.value);
    setValue(input, usual[name]);
    input.classList.add("autofilled");
    count++;
  }
  if (!count) return;
  autofill.querySelector("span").textContent =
    `${count} kolom terisi mengikuti KBLI ${field("kbli").value.trim()} pada data sebelumnya. Periksa sebelum menyimpan.`;
  autofill.hidden = false;
}

/* ---------- Data serupa ---------- */

const similar = document.getElementById("similar");
let similarSequence = 0;

async function checkSimilar() {
  const current = ++similarSequence;
  const query = new URLSearchParams({
    id: editId, nomor_izin: field("nomor_izin").value.trim(), nomor_permohonan: field("nomor_permohonan").value.trim(),
  });
  if (!query.get("nomor_izin") && !query.get("nomor_permohonan")) { similar.hidden = true; return; }
  try {
    const response = await fetch("/api/serupa?" + query);
    if (!response.ok || current !== similarSequence) return;
    const found = await response.json();
    if (current !== similarSequence) return;
    similar.hidden = !found.length;
    const parts = found.flatMap((item, i) => {
      const link = document.createElement("a");
      link.href = "/data/" + item.id;
      link.target = "_blank";
      link.textContent = `${item.nama || "(tanpa nama)"} (ID ${item.id})`;
      return [i ? ", " : "", link, `, ${item.alasan} sama`];
    });
    similar.querySelector("span").replaceChildren("Sudah ada data serupa: ", ...parts, ". Pastikan ini bukan input ganda.");
  } catch { /* peringatan ini tidak wajib; form tetap bisa disimpan */ }
}

/* ---------- Masa berlaku cepat ---------- */

let validityYears = 0; // pilihan "n tahun" yang sedang dipakai

function markValidity(years) {
  validityYears = years;
  for (const button of form.querySelectorAll("[data-years]")) {
    button.setAttribute("aria-pressed", String(Number(button.dataset.years) === years));
  }
}

function applyValidity() {
  const start = field("tanggal_izin").value;
  if (!validityYears || !/^\d{4}-\d{2}-\d{2}$/.test(start)) return;
  field("masa_berlaku").value = Fields.addYears(start, validityYears);
}

for (const button of form.querySelectorAll("[data-years]")) {
  button.addEventListener("click", () => {
    const years = Number(button.dataset.years);
    if (!/^\d{4}-\d{2}-\d{2}$/.test(field("tanggal_izin").value)) {
      markValidity(years);
      field("tanggal_izin").focus();
      return setStatus(`Isi tanggal izin, nanti masa berlaku dihitung ${years} tahun dari situ.`);
    }
    lifetime.checked = false;
    applyLifetime();
    markValidity(years);
    applyValidity();
    saveDraft();
    updateProgress();
  });
}

/* ---------- Petunjuk, pilihan bertingkat, dan draf ---------- */

function updateHints() {
  const digits = field("nib").value.replace(/\D/g, "");
  document.getElementById("nib-hint").textContent =
    field("nib").value && digits.length !== 13 ? `NIB biasanya 13 digit, saat ini ${digits.length}.` : "";
}

function formatRupiah(input) {
  const digits = input.value.replace(/\D/g, "").replace(/^0+(?=\d)/, "");
  input.value = digits.replace(/\B(?=(\d{3})+(?!\d))/g, ".");
}

function updateDocuments() {
  const select = field("jenis_dokumen");
  const current = select.value;
  const list = documents[field("kategori_perizinan").value] || [];
  select.disabled = !list.length;
  select.replaceChildren(
    new Option(list.length ? "" : "Pilih kategori dulu", ""),
    ...list.map((name) => new Option(name)),
  );
  select.value = list.includes(current) ? current : "";
}

const lifetime = document.getElementById("lifetime");

function applyLifetime() {
  const input = field("masa_berlaku");
  if (lifetime.checked) input.value = input.dataset.lifetime;
  else if (input.value === input.dataset.lifetime) input.value = "";
  input.readOnly = lifetime.checked;
}

function collect() {
  const data = {};
  for (const element of form.elements) {
    if (element.name) data[element.name] = element.value;
  }
  return data;
}

// Isian salinan tidak menimpa draf yang belum selesai.
function saveDraft() {
  if (!editId && !copied) storage.set(draftKey, JSON.stringify(collect()));
}

// Nilai lama di luar daftar pilihan atau bukan tanggal baku tetap ditampilkan,
// supaya tidak terhapus diam-diam saat disimpan.
function setValue(input, value) {
  if (input.tagName === "SELECT" && value && ![...input.options].some((o) => o.value === value)) {
    input.append(new Option(value));
    input.disabled = false;
  }
  input.value = value;
}

function restore() {
  let values = {};
  try {
    values = JSON.parse(editId || copied ? form.dataset.record : storage.get(draftKey)) || {};
  } catch { /* draf rusak */ }
  setValue(field("sektor"), values.sektor || (editId || copied ? "" : storage.get(sektorKey) || ""));
  setValue(field("kategori_perizinan"), values.kategori_perizinan || "");
  updateDocuments();
  for (const [name, value] of Object.entries(values)) {
    if (name !== "sektor" && name !== "kategori_perizinan" && field(name)) setValue(field(name), value);
  }
  formatRupiah(field("rencana_investasi"));
  lifetime.checked = field("masa_berlaku").value === field("masa_berlaku").dataset.lifetime;
  applyLifetime();
  updateHints();
  updateProgress();
}

// Jumlah isian terisi di tiap bagian, supaya terlihat apa yang masih tersisa.
function updateProgress() {
  for (const section of form.querySelectorAll("fieldset")) {
    const inputs = [...section.querySelectorAll("[name]")];
    let badge = section.querySelector("legend small");
    if (!badge) {
      badge = document.createElement("small");
      section.querySelector("legend").append(" ", badge);
    }
    const done = inputs.filter((input) => input.value.trim()).length;
    badge.textContent = `${done} dari ${inputs.length} terisi`;
    badge.classList.toggle("done", done === inputs.length);
  }
}

function onChange(input) {
  if (input.name === "kategori_perizinan") updateDocuments();
  if (input.name === "sektor") storage.set(sektorKey, input.value);
  if (input.name === "rencana_investasi") formatRupiah(input);
  if (input === lifetime) {
    markValidity(0);
    applyLifetime();
  }
  if (input.name === "tanggal_izin") applyValidity();
  if (input.name === "masa_berlaku") markValidity(0);
  updateHints();
  saveDraft();
  updateProgress();
}

/* ---------- Keyboard ---------- */

function focusNext(current) {
  const order = [...form.querySelectorAll("input, select, textarea, #save")]
    .filter((element) => element.offsetParent && element.tabIndex >= 0
      && !element.disabled && !element.readOnly && element.type !== "checkbox");
  order[order.indexOf(current) + 1]?.focus();
}

form.addEventListener("keydown", (event) => {
  if (event.isComposing) return;
  const open = !list.hidden && event.target === active;

  if (event.key === "Enter" && (event.ctrlKey || event.metaKey)) {
    event.preventDefault();
    if (event.shiftKey && saveAgain) saveAgain.click();
    else form.requestSubmit();
  } else if (open && event.key === "ArrowDown") {
    event.preventDefault();
    highlight(selected + 1);
  } else if (open && event.key === "ArrowUp") {
    event.preventDefault();
    highlight(selected < 0 ? -1 : selected - 1);
  } else if (open && event.key === "Escape") {
    closeList();
  } else if (open && selected >= 0 && (event.key === "Enter" || event.key === "Tab")) {
    if (event.key === "Enter") event.preventDefault();
    const input = active;
    choose(selected);
    if (event.key === "Enter") focusNext(input);
  } else if (event.key === "Enter" && !["TEXTAREA", "BUTTON"].includes(event.target.tagName)) {
    event.preventDefault();
    closeList();
    focusNext(event.target);
  }
});

// Ctrl+S menyimpan dari mana saja di halaman ini, bukan menyimpan halaman webnya.
document.addEventListener("keydown", (event) => {
  if (!(event.ctrlKey || event.metaKey) || event.shiftKey || event.altKey || event.key.toLowerCase() !== "s") return;
  event.preventDefault();
  document.activeElement?.blur?.(); // terapkan dulu isian yang sedang diketik
  form.requestSubmit();
});

for (const name of ["nomor_izin", "nomor_permohonan"]) field(name).addEventListener("change", checkSimilar);
field("kbli").addEventListener("change", () => { fillFromKbli(); saveDraft(); updateProgress(); });

for (const input of form.querySelectorAll("[data-suggest]")) {
  input.setAttribute("role", "combobox");
  input.setAttribute("aria-autocomplete", "list");
  input.setAttribute("aria-controls", "suggestions");
  input.setAttribute("aria-expanded", "false");
  input.addEventListener("input", () => openList(input));
  input.addEventListener("blur", closeList);
}

form.addEventListener("input", (event) => {
  // Kolom yang diubah petugas tidak lagi dianggap hasil isi otomatis.
  if (filled.delete(event.target.name)) event.target.classList.remove("autofilled");
  onChange(event.target);
});

/* ---------- Simpan ---------- */

function setStatus(message, kind = "") {
  statusLine.textContent = message;
  statusLine.className = kind;
}

// keep adalah nama kolom yang isinya dipertahankan untuk input berikutnya.
function resetForm(keep = ["sektor"]) {
  const kept = keep.map((name) => [name, field(name).value]);
  form.reset();
  for (const [name, value] of kept) setValue(field(name), value);
  forgetAutofill();
  updateDocuments();
  markValidity(0);
  applyLifetime();
  updateHints();
  similarSequence++;
  similar.hidden = true;
  storage.remove(draftKey);
  if (keep.length > 1) saveDraft();
  updateProgress();
}

document.getElementById("clear")?.addEventListener("click", () => {
  if (!confirm("Kosongkan semua isian?")) return;
  resetForm();
  setStatus("");
});

// Kembali ke tabel dengan pencarian dan halaman yang tadi dibuka.
const referrer = document.referrer && new URL(document.referrer);
const back = referrer && referrer.origin === location.origin && referrer.pathname === "/data"
  ? referrer.pathname + referrer.search : "/data";
document.getElementById("cancel")?.setAttribute("href", back);

function markMissing(input, missing) {
  input.setAttribute("aria-invalid", String(missing));
}
form.addEventListener("input", (event) => {
  if (event.target.required && event.target.value.trim()) markMissing(event.target, false);
});

let saving = false;
let keepCompany = false;
const saveAgain = document.getElementById("save-again");
saveAgain?.addEventListener("click", () => {
  document.activeElement?.blur?.();
  keepCompany = true;
  form.requestSubmit();
});

form.addEventListener("submit", async (event) => {
  event.preventDefault();
  const again = keepCompany;
  keepCompany = false;
  if (saving) return;
  closeList();

  const required = [...form.querySelectorAll("[required]")];
  for (const element of required) markMissing(element, !element.value.trim());
  const missing = required.find((element) => !element.value.trim());
  if (missing) {
    missing.focus();
    return setStatus("Sektor, kategori, dan nama pengguna layanan wajib diisi.", "error");
  }

  const unread = Fields.problem(form);
  if (unread) {
    unread.focus();
    return setStatus("Ada tanggal yang belum terbaca. Contoh: 17082026 atau 17/08/2026.", "error");
  }

  saving = true;
  const buttons = [document.getElementById("save"), saveAgain].filter(Boolean);
  for (const button of buttons) button.disabled = true;
  setStatus("Menyimpan…");
  try {
    const response = await fetch(editId ? `/api/perizinan/${editId}?versi=${encodeURIComponent(form.dataset.version)}` : "/api/perizinan", {
      method: editId ? "PUT" : "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(collect()),
    });
    const body = await response.json().catch(() => ({}));
    if (!response.ok) throw new Error(body.error || "Data belum tersimpan.");

    if (editId) {
      leaving = true;
      const target = new URL(back, location.origin);
      target.searchParams.set("pesan", "tersimpan");
      return location.assign(target);
    }
    const name = field("nama_pengguna_layanan").value;
    if (copied && !again) {
      // Kembali ke form biasa, supaya draf yang tadi tertunda muncul lagi.
      storage.set(savedKey, `Tersimpan: ${name} (ID ${body.id}).`);
      return location.assign("/");
    }
    resetForm(again ? SAME_COMPANY : undefined);
    setStatus(`Tersimpan: ${name} (ID ${body.id}).${again ? " Lanjut izin berikutnya untuk perusahaan yang sama." : ""}`, "ok");
    window.scrollTo({ top: 0, behavior: "smooth" });
    field(again ? "jenis_dokumen" : "nama_pengguna_layanan").focus({ preventScroll: true });
    loadSuggestions();
  } catch (error) {
    setStatus(`${error.message} Isian kamu masih ada.`, "error");
  } finally {
    saving = false;
    for (const button of buttons) button.disabled = false;
  }
});

restore();
loadSuggestions();

const saved = !editId && !copied && storage.get(savedKey);
if (saved) {
  setStatus(saved, "ok");
  storage.remove(savedKey);
}

// Mode edit tidak punya draf, jadi perubahan yang belum disimpan diingatkan.
let leaving = false;
const original = JSON.stringify(collect());
addEventListener("beforeunload", (event) => {
  if (editId && !leaving && JSON.stringify(collect()) !== original) event.preventDefault();
});
