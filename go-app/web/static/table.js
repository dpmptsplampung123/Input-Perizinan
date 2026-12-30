"use strict";

/* Edit cepat di tabel data mode "semua kolom". Satu sel disimpan sendiri-sendiri
   lewat PATCH, jadi tidak ada tombol "Simpan perubahan" yang bisa terlupa. */

let editing = null;

function options() {
  const holder = document.getElementById("full-table");
  return holder ? JSON.parse(holder.dataset.options) : {};
}

function toast(cell, message, kind) {
  cell.classList.remove("saved", "failed");
  cell.title = kind === "failed" ? message : "";
  cell.classList.add(kind);
  if (kind === "saved") setTimeout(() => cell.classList.remove("saved"), 1200);
}

function selectChoices(cell) {
  const all = options();
  const field = cell.dataset.col;
  if (field === "jenis_dokumen") {
    const category = cell.closest("tr").querySelector('[data-col="kategori_perizinan"]').dataset.value;
    return ["", ...(all.jenis_dokumen[category] || [])];
  }
  const list = all[field] || [];
  return field === "resiko" || field === "jenis_permohonan" ? ["", ...list] : list;
}

function buildEditor(cell) {
  const kind = cell.dataset.kind;
  const value = cell.dataset.value;
  if (kind === "select") {
    const select = document.createElement("select");
    const choices = selectChoices(cell);
    // Nilai lama yang tidak ada di daftar tetap ditampilkan supaya tidak hilang diam-diam.
    if (value && !choices.includes(value)) choices.push(value);
    for (const choice of choices) select.append(new Option(choice || "(kosong)", choice));
    select.value = value;
    return select;
  }
  const input = document.createElement("input");
  if (kind === "date") {
    input.type = "date";
  } else {
    input.type = "text";
    if (kind === "number") input.inputMode = "numeric";
    if (kind === "masa") {
      input.dataset.date = "bebas";
      input.dataset.lifetime = options().lifetime;
      input.setAttribute("list", "lifetime-list");
      ensureLifetimeList();
    }
  }
  input.value = value;
  return input;
}

function ensureLifetimeList() {
  if (document.getElementById("lifetime-list")) return;
  const list = document.createElement("datalist");
  list.id = "lifetime-list";
  list.append(new Option(options().lifetime));
  document.body.append(list);
}

function open(cell) {
  if (editing || cell.classList.contains("saving")) return;
  cell.classList.remove("failed");
  cell.title = "";
  const editor = buildEditor(cell);
  editor.className = "cell-editor";
  editor.setAttribute("form", "tidak-ada"); // supaya Enter tidak ikut mengirim form hapus
  editor.setAttribute("aria-label", "Ubah " + cell.dataset.col.replaceAll("_", " "));
  cell.dataset.shown = cell.textContent;
  cell.replaceChildren(editor);
  cell.classList.add("editing");
  editing = { cell, editor };
  Fields.enhance(cell);
  editor.focus();
  if (editor.tagName === "SELECT") Fields.open(editor);
  if (editor.select && editor.tagName === "INPUT" && editor.type === "text") editor.select();
}

function close(cell, text, stay = true) {
  cell.classList.remove("editing");
  cell.textContent = text;
  editing = null;
  if (stay) cell.focus(); // jangan merebut fokus kalau petugas sudah mengeklik tempat lain
}

async function commit() {
  if (!editing) return;
  const { cell, editor } = editing;
  // Dicatat sebelum isian dilepas: setelah Enter, sel tetap terpilih untuk lanjut dengan keyboard.
  const stay = cell.contains(document.activeElement);
  if (Fields.problem(cell)) {
    announce("Tanggal tidak dikenali, jadi tidak disimpan. Contoh: 17082026 atau 17/08/2026.");
    return close(cell, cell.dataset.shown, stay);
  }
  const before = cell.dataset.value;
  const after = editor.value.trim();
  if (after === before) return close(cell, cell.dataset.shown, stay);

  editing = null;
  cell.classList.remove("editing");
  cell.classList.add("saving");
  cell.textContent = cell.dataset.shown;
  if (stay) cell.focus();
  try {
    const response = await fetch("/api/perizinan/" + cell.closest("tr").dataset.id, {
      method: "PATCH",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ field: cell.dataset.col, value: after }),
    });
    if (response.status === 401) return location.assign("/login");
    const result = await response.json().catch(() => ({}));
    if (!response.ok) throw new Error(result.error || "Perubahan belum tersimpan.");

    cell.dataset.value = result.value;
    cell.textContent = result.display;
    const row = cell.closest("tr");
    row.querySelector('[data-col="updated_by"]').textContent = result.updated_by;
    row.querySelector('[data-col="updated_at"]').textContent = result.updated_at;
    // Kategori baru berarti pilihan jenis dokumen berubah, jadi nilai lamanya tidak dipaksa.
    toast(cell, "", "saved");
  } catch (error) {
    toast(cell, error.message, "failed");
    cell.dataset.error = error.message;
    announce(error.message);
  } finally {
    cell.classList.remove("saving");
  }
}

function announce(message) {
  let box = document.getElementById("edit-error");
  if (!box) {
    box = document.createElement("p");
    box.id = "edit-error";
    box.className = "alert error";
    box.setAttribute("role", "alert");
    document.getElementById("results").prepend(box);
  }
  box.textContent = message;
  clearTimeout(box.timer);
  box.timer = setTimeout(() => box.remove(), 6000);
}

document.addEventListener("dblclick", (event) => {
  const cell = event.target.closest("td.editable");
  if (cell) open(cell);
});

document.addEventListener("keydown", (event) => {
  if (editing) {
    if (event.key === "Enter" && editing.cell.contains(event.target)) { event.preventDefault(); commit(); }
    if (event.key === "Escape") { event.stopPropagation(); close(editing.cell, editing.cell.dataset.shown); }
    return;
  }
  const cell = event.target.closest?.("td.editable");
  if (cell && (event.key === "Enter" || event.key === "F2")) { event.preventDefault(); open(cell); }
});

document.addEventListener("focusout", (event) => {
  // Pindah ke tombol kalender atau ke jendela lain belum berarti selesai mengisi.
  if (!editing?.cell.contains(event.target)) return;
  setTimeout(() => { if (editing && !editing.cell.contains(document.activeElement)) commit(); }, 0);
});
document.addEventListener("change", (event) => {
  if (editing && event.target === editing.editor && event.target.tagName === "SELECT") commit();
});
