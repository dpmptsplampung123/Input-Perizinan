"use strict";

const form = document.getElementById("import");
const options = document.getElementById("sheet-options");
const preview = document.getElementById("preview");
const commit = document.getElementById("commit");
const status = document.getElementById("status");
const note = document.getElementById("import-status");

const columns = [
  ["Nama", "nama_pengguna_layanan"], ["NIB", "nib"], ["Jenis usaha", "jenis_usaha"],
  ["Nomor permohonan", "nomor_permohonan"], ["Tgl. permohonan", "tanggal_permohonan"],
  ["Nomor izin", "nomor_izin"], ["Tgl. izin", "tanggal_izin"], ["Berlaku hingga", "masa_berlaku"],
  ["Alamat", "alamat"], ["Lokasi usaha", "lokasi_usaha"], ["Risiko", "resiko"],
];

let total = 0;
let sequence = 0;

function say(element, message, kind = "") {
  element.textContent = message;
  element.className = kind;
}

function element(tag, text) {
  const node = document.createElement(tag);
  if (text !== undefined) node.textContent = text;
  return node;
}

// Pilihan petugas dikirim ulang bersama berkas, jadi server tidak menyimpan apa pun.
function body() {
  const data = new FormData(form);
  data.append("lewati", document.getElementById("skip-duplicates").checked ? "ya" : "tidak");
  if (options.hidden) for (const key of ["sheet", "headerRow", "dataRow"]) data.delete(key);
  return data;
}

async function send(url, data) {
  const response = await fetch(url, { method: "POST", body: data });
  if (response.status === 401) {
    location.assign("/login");
    throw new Error("Sesi berakhir.");
  }
  const result = await response.json().catch(() => ({}));
  if (!response.ok) throw new Error(result.error || "Permintaan gagal. Coba lagi.");
  return result;
}

function render(result) {
  const sheet = form.elements.namedItem("sheet");
  sheet.replaceChildren(...result.sheets.map((name) => new Option(name, name)));
  sheet.value = result.sheet;
  form.elements.namedItem("headerRow").value = result.headerRow;
  form.elements.namedItem("dataRow").value = result.dataRow;

  const mapping = result.mapping || {};
  document.getElementById("mapping").replaceChildren(...result.fields.map((field) => {
    const label = element("label", field.label);
    const select = element("select");
    select.name = "map." + field.key;
    select.append(new Option("(tidak diambil)", "-1"));
    result.headers.forEach((header, i) => {
      if (header.trim()) select.append(new Option(header.replace(/\s+/g, " "), i));
    });
    select.value = field.key in mapping ? mapping[field.key] : "-1";
    label.append(select);
    return label;
  }));
  Fields.enhance(document.getElementById("mapping"));
  document.getElementById("mapping-summary").textContent =
    `${Object.keys(mapping).length} dari ${result.fields.length} kolom terpasang`;
  options.hidden = false;

  const warnings = [];
  if (!result.headers.length) warnings.push("Baris judul kolom kosong. Periksa nomor barisnya.");
  else if (!("nama_pengguna_layanan" in mapping)) warnings.push("Kolom nama pengguna layanan belum terpasang.");
  if (result.withoutName) warnings.push(`${result.withoutName} baris tidak punya nama pengguna layanan.`);
  const warning = document.getElementById("preview-warning");
  warning.textContent = warnings.join(" ");
  warning.hidden = !warnings.length;

  const duplicates = document.getElementById("duplicates");
  duplicates.hidden = !result.duplicates;
  duplicates.querySelector("span").textContent =
    `Lewati ${result.duplicates} baris yang nomor izinnya sudah ada di database.`;

  const head = element("tr");
  head.append(...columns.map(([title]) => element("th", title)));
  const rows = result.preview.map((permit) => {
    const row = element("tr");
    row.append(...columns.map(([, key]) => {
      // Tanggal yang terbaca ditampilkan seperti di tabel data.
      const value = (permit[key] || "").replace(/^(\d{4})-(\d{2})-(\d{2})$/, "$3/$2/$1");
      const cell = element("td", value || "-");
      cell.title = value;
      return cell;
    }));
    return row;
  });
  const table = document.getElementById("preview-table");
  const thead = element("thead");
  thead.append(head);
  const tbody = element("tbody");
  tbody.append(...rows);
  table.replaceChildren(thead, tbody);

  total = result.total;
  preview.hidden = false;
  commit.disabled = !total;
  commit.textContent = total ? `Import ${total} data` : "Tidak ada baris data";
  say(status, total > result.preview.length
    ? `Menampilkan ${result.preview.length} dari ${total} baris.`
    : `${total} baris terbaca.`);
}

async function refresh() {
  const file = form.elements.namedItem("file");
  const ready = file.files.length && form.elements.namedItem("sektor").value && form.elements.namedItem("kategori").value;
  if (!ready) {
    say(note, file.files.length ? "Pilih sektor dan kategori untuk melihat hasilnya." : "");
    return;
  }
  const current = ++sequence;
  document.getElementById("import-errors").hidden = true;
  commit.disabled = true;
  say(note, "Membaca berkas…");
  try {
    const result = await send("/api/import/pratinjau", body());
    if (current !== sequence) return;
    render(result);
    say(note, "");
  } catch (error) {
    if (current !== sequence) return;
    preview.hidden = true;
    say(note, error.message, "error");
  }
}

form.addEventListener("change", (event) => {
  const name = event.target.name;
  // Berkas, sheet, atau baris judul baru: tebak ulang pasangan kolomnya.
  if (["file", "sheet", "headerRow"].includes(name)) {
    document.getElementById("mapping").replaceChildren();
    if (name === "file") options.hidden = true;
    if (name === "headerRow") form.elements.namedItem("dataRow").value = "";
  }
  refresh();
});
document.getElementById("skip-duplicates").addEventListener("change", refresh);
form.addEventListener("submit", (event) => event.preventDefault());

commit.addEventListener("click", async () => {
  if (!confirm(`Simpan ${total} data ke database?`)) return;
  commit.disabled = true;
  say(status, "Menyimpan…");
  try {
    const result = await send("/api/import", body());
    form.reset();
    document.getElementById("import-errors").hidden = true;
    options.hidden = true;
    preview.hidden = true;
    document.getElementById("mapping").replaceChildren();
    const failures = result.errors || [];
    const box = document.getElementById("import-errors");
    box.hidden = !result.failed;
    document.getElementById("import-error-list").replaceChildren(...failures.map((line) => element("li", line)));
    if (result.failed) {
      const more = result.failed > failures.length ? ` (${failures.length} pertama ditampilkan)` : "";
      say(note, `${result.imported} data berhasil diimport, ${result.failed} gagal${more}.`, "error");
      box.open = true;
    } else {
      say(note, `${result.imported} data berhasil diimport.`, "ok");
    }
  } catch (error) {
    commit.disabled = false;
    say(status, error.message, "error");
  }
});
