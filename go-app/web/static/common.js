"use strict";

/* Menu di layar kecil */
const menuButton = document.getElementById("menu-button");
const scrim = document.getElementById("scrim");

function setMenu(open) {
  document.body.classList.toggle("nav-open", open);
  menuButton?.setAttribute("aria-expanded", String(open));
  if (scrim) scrim.hidden = !open;
}
menuButton?.addEventListener("click", () => setMenu(!document.body.classList.contains("nav-open")));
scrim?.addEventListener("click", () => setMenu(false));
document.addEventListener("keydown", (event) => {
  if (event.key === "Escape") setMenu(false);
});

/* Ctrl+K atau "/" membuka pencarian dari halaman mana pun */
document.addEventListener("keydown", (event) => {
  const search = document.getElementById("quick-search");
  if (!search) return;
  const typing = event.target.closest?.("input, textarea, select, [contenteditable]");
  if (((event.ctrlKey || event.metaKey) && event.key.toLowerCase() === "k") || (event.key === "/" && !typing)) {
    event.preventDefault();
    search.focus();
    search.select();
  }
});

/* Keluar: draf berisi data perusahaan tidak ditinggalkan di komputer bersama */
document.getElementById("logout")?.addEventListener("submit", (event) => {
  try { localStorage.removeItem("draf:" + event.target.dataset.user); } catch { /* diabaikan */ }
});

for (const button of document.querySelectorAll("[data-reveal]")) {
  button.addEventListener("click", () => {
    const input = document.getElementById(button.dataset.reveal);
    const show = input.type === "password";
    input.type = show ? "text" : "password";
    button.setAttribute("aria-pressed", String(show));
  });
}

/* Konfirmasi sebelum tindakan yang menghapus */
document.addEventListener("submit", (event) => {
  const message = event.submitter?.dataset.confirm || event.target.dataset.confirm;
  if (!message) return;
  const count = event.target.querySelectorAll('input[name="id"]:checked').length;
  if (!confirm(message.replace("{n}", count))) event.preventDefault();
});

/* Pilihan baris pada tabel */
function updateSelection() {
  const boxes = [...document.querySelectorAll('input[name="id"]')];
  const count = boxes.filter((box) => box.checked).length;
  const label = document.getElementById("selected-count");
  if (!label) return;
  label.textContent = count ? `${count} data dipilih` : "Belum ada yang dipilih";
  for (const button of document.querySelectorAll("[data-needs-selection]")) button.disabled = !count;
  const all = document.getElementById("select-all");
  if (all) {
    all.checked = count > 0 && count === boxes.length;
    all.indeterminate = count > 0 && count < boxes.length;
  }
}
document.addEventListener("change", (event) => {
  if (event.target.id === "select-all") {
    for (const box of document.querySelectorAll('input[name="id"]')) box.checked = event.target.checked;
  }
  if (event.target.id === "select-all" || event.target.name === "id") updateSelection();
});
updateSelection();

/* Filter langsung: ambil halaman yang sama lalu ganti bagian hasilnya saja */
const live = document.querySelector("form[data-live]");

function showPeriodFields() {
  const type = live?.elements.namedItem("tipe")?.value;
  if (!type) return;
  for (const label of live.querySelectorAll("[data-period]")) {
    label.hidden = !label.dataset.period.split(" ").includes(type);
  }
}

if (live) {
  let timer;
  let request;

  async function apply() {
    showPeriodFields();
    const query = new URLSearchParams(new FormData(live));
    for (const [key, value] of [...query]) if (!value) query.delete(key);
    const url = live.getAttribute("action") + "?" + query;

    request?.abort();
    request = new AbortController();
    const results = document.getElementById("results");
    results.setAttribute("aria-busy", "true");
    try {
      const response = await fetch(url, { signal: request.signal });
      if (response.redirected && new URL(response.url).pathname === "/login") return location.assign("/login");
      if (!response.ok) return location.assign(url);
      const page = new DOMParser().parseFromString(await response.text(), "text/html");
      results.replaceWith(page.getElementById("results"));
      history.replaceState(null, "", url);
      const clear = live.querySelector("[data-clear]");
      if (clear) clear.hidden = ![...query.keys()].some((key) => key !== "kolom" && key !== "urut");
      updateSelection();
    } catch (error) {
      if (error.name !== "AbortError") location.assign(url);
    }
  }

  live.addEventListener("input", (event) => {
    if (event.target.type !== "search") return;
    clearTimeout(timer);
    timer = setTimeout(apply, 200);
  });
  live.addEventListener("change", (event) => {
    if (event.target.tagName === "SELECT") apply();
  });
  live.addEventListener("submit", (event) => {
    event.preventDefault();
    clearTimeout(timer);
    apply();
  });
  showPeriodFields();
}
