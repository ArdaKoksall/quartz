"use strict";

const byId = (id) => document.getElementById(id);
const state = {
  tables: [],
  table: null,
  page: null,
  mode: "table", // "table" | "migrations"
  migrations: null,
  view: "records",
  limit: 25,
  offset: 0,
  search: "",
  sort: "",
  direction: "asc",
  request: null,
  loading: false,
  error: "",
};
let searchTimer;
let recordJSON = "";

function node(tag, className = "", text = "") {
  const element = document.createElement(tag);
  if (className) element.className = className;
  element.textContent = text;
  return element;
}

function gridIcon() {
  const icon = node("i", "grid-icon");
  icon.setAttribute("aria-hidden", "true");
  return icon;
}

async function getJSON(url, signal) {
  const response = await fetch(url, { signal });
  const text = await response.text();
  let body = null;
  try {
    body = text ? JSON.parse(text) : null;
  } catch {
    body = null;
  }
  if (!response.ok) {
    throw new Error(body?.error || text.trim() || response.statusText || "The panel could not complete this request.");
  }
  if (body === null) {
    throw new Error("The panel received an unexpected empty response.");
  }
  return body;
}

function showMessage(container, title, description = "", retry = null) {
  container.replaceChildren(gridIcon(), node("strong", "", title));
  if (description) container.append(node("p", "", description));
  if (retry) {
    const button = node("button", "button", "Try again");
    button.type = "button";
    button.addEventListener("click", retry);
    container.append(button);
  }
}

function formatEstimate(n) {
  if (typeof n !== "number" || n < 0) return "";
  if (n >= 1000000) return `${(n / 1000000).toFixed(1)}M`;
  if (n >= 1000) return `${(n / 1000).toFixed(1)}k`;
  return String(n);
}

function renderNavigation() {
  const filter = byId("table-search").value.trim().toLowerCase();
  const groups = new Map();
  for (const table of state.tables) {
    if (!`${table.schema}.${table.name}`.toLowerCase().includes(filter)) continue;
    if (!groups.has(table.schema)) groups.set(table.schema, []);
    groups.get(table.schema).push(table);
  }

  const navigation = byId("relations");
  navigation.replaceChildren();
  if (!groups.size) {
    navigation.append(node("p", "nav-note", filter ? "No matching tables or views." : "No tables or views to display."));
  }
  for (const [schema, tables] of groups) {
    const group = node("section", "schema-group");
    group.append(node("h3", "", schema));
    for (const table of tables) {
      const link = node("button", "table-link");
      link.type = "button";
      const active = state.mode === "table" && state.table?.id === table.id;
      link.setAttribute("aria-current", String(active));
      link.title = `${table.schema}.${table.name}`;
      link.append(gridIcon(), node("span", "table-link-name", table.name));
      const est = formatEstimate(table.rowEstimate);
      if (est) link.append(node("span", "table-badge", est));
      link.addEventListener("click", () => selectTable(table));
      group.append(link);
    }
    navigation.append(group);
  }
  byId("migrations-nav").setAttribute("aria-current", String(state.mode === "migrations"));
}

function showSidebar(open) {
  byId("sidebar").classList.toggle("open", open);
  byId("menu").setAttribute("aria-expanded", String(open));
}

function renderHeading() {
  const breadcrumb = byId("breadcrumb");
  breadcrumb.textContent = "Database";
  if (state.mode === "migrations") {
    byId("title").textContent = "Migrations";
    byId("relation-context").textContent = "quartz_meta · Migration history";
    breadcrumb.append(node("span", "separator", "/"), node("strong", "", "Migrations"));
    byId("browser").hidden = true;
    byId("migrations-panel").hidden = false;
    byId("message").hidden = true;
    return;
  }
  byId("migrations-panel").hidden = true;
  byId("title").textContent = state.table?.name || "Database";
  byId("relation-context").textContent = state.table ? `${state.table.schema} · ${state.table.kind}` : "PostgreSQL";
  if (state.table) {
    breadcrumb.append(node("span", "separator", "/"), node("span", "", state.table.schema),
      node("span", "separator", "/"), node("strong", "", state.table.name));
  }
  byId("browser").hidden = !state.table;
  byId("message").hidden = Boolean(state.table);
}

function selectTable(table) {
  clearTimeout(searchTimer);
  showSidebar(false);
  state.mode = "table";
  state.table = table;
  state.view = "records";
  state.offset = 0;
  state.search = "";
  state.sort = "";
  state.direction = "asc";
  state.page = null;
  state.error = "";
  byId("row-search").value = "";
  renderNavigation();
  renderHeading();
  if (table) {
    loadPage();
  } else {
    state.request?.abort();
    showMessage(byId("message"), "No tables or views", "Create a table in this database, then refresh the panel.");
  }
}

async function openMigrations() {
  clearTimeout(searchTimer);
  showSidebar(false);
  state.request?.abort();
  state.mode = "migrations";
  renderNavigation();
  renderHeading();
  const container = byId("migrations-data");
  container.setAttribute("aria-busy", "true");
  const loadingMsg = node("div", "empty-state");
  showMessage(loadingMsg, "Loading migration history…");
  container.replaceChildren(loadingMsg);
  try {
    const history = await getJSON("/api/migrations");
    state.migrations = history;
    renderMigrations(history);
  } catch (error) {
    const errMsg = node("div", "empty-state");
    showMessage(errMsg, "Could not load migrations", error.message, openMigrations);
    container.replaceChildren(errMsg);
  } finally {
    container.setAttribute("aria-busy", "false");
  }
}

function renderMigrations(history) {
  const container = byId("migrations-data");
  if (!history.available) {
    const msg = node("div", "empty-state");
    showMessage(msg, "No Quartz migration history", "Run quartz init or quartz migrate apply to create quartz_meta.migrations.");
    container.replaceChildren(msg);
    return;
  }
  if (!history.migrations.length) {
    const msg = node("div", "empty-state");
    showMessage(msg, "No migrations recorded", "Applied migrations will appear here.");
    container.replaceChildren(msg);
    return;
  }
  const table = node("table", "data-table");
  table.setAttribute("aria-label", "Quartz migration history");
  const header = table.createTHead().insertRow();
  for (const label of ["Version", "Name", "Applied at", "SHA-256 Checksum"]) header.append(headerCell(label));
  const body = table.createTBody();
  for (const m of history.migrations) {
    const row = body.insertRow();
    row.append(
      node("td", "schema-value", String(m.version)),
      node("td", "schema-value", m.name),
      node("td", "schema-value", new Date(m.appliedAt).toLocaleString()),
      node("td", "schema-value schema-muted", m.checksum.slice(0, 16) + "…"),
    );
  }
  container.replaceChildren(table);
}

async function loadTables() {
  const refresh = byId("refresh");
  refresh.disabled = true;
  try {
    const catalog = await getJSON("/api/tables");
    state.tables = catalog.tables ?? [];
    byId("database").textContent = catalog.database;
    byId("connection-status").textContent = "PostgreSQL · Connected";
    byId("connection-dot").dataset.state = "connected";
    byId("table-count").textContent = String(state.tables.length);
    if (state.mode === "migrations") {
      renderNavigation();
      await openMigrations();
      return;
    }
    const current = state.tables.find((table) => table.id === state.table?.id);
    if (current) {
      state.table = current;
      renderNavigation();
      renderHeading();
      await loadPage();
    } else {
      selectTable(state.tables[0] ?? null);
    }
  } catch (error) {
    byId("connection-dot").dataset.state = "error";
    byId("connection-status").textContent = "Could not load tables";
    if (state.table && state.mode === "table") {
      state.error = error.message;
      renderPage();
    } else {
      state.mode = "table";
      renderHeading();
      showMessage(byId("message"), "Could not load tables", error.message, loadTables);
    }
  } finally {
    refresh.disabled = false;
  }
}

async function loadPage() {
  state.request?.abort();
  const request = new AbortController();
  state.request = request;
  state.loading = true;
  state.error = "";
  renderPage();

  const params = new URLSearchParams({
    offset: state.offset,
    limit: state.limit,
    search: state.search,
    sort: state.sort,
    direction: state.direction,
  });
  try {
    const result = await getJSON(`/api/tables/${state.table.id}?${params}`, request.signal);
    if (request.signal.aborted) return;
    if (!result.rows.length && state.offset > 0) {
      state.offset = 0;
      await loadPage();
      return;
    }
    state.page = result;
  } catch (error) {
    if (request.signal.aborted) return;
    state.page = null;
    state.error = error.message;
  } finally {
    if (state.request === request && !request.signal.aborted) {
      state.loading = false;
      renderPage();
    }
  }
}

function dataTable() {
  const table = node("table", "data-table");
  table.setAttribute("aria-label", `${state.table.name} ${state.view}`);
  return table;
}

function headerCell(text = "", className = "") {
  const cell = node("th", className, text);
  cell.scope = "col";
  return cell;
}

function changeSort(column) {
  state.direction = state.sort === column && state.direction === "asc" ? "desc" : "asc";
  state.sort = column;
  state.offset = 0;
  loadPage();
}

function recordsTable(page) {
  const table = dataTable();
  const header = table.createTHead().insertRow();
  header.append(headerCell("#", "row-index"));
  for (const column of page.columns) {
    const cell = headerCell();
    const sorted = state.sort === column.name;
    if (sorted) cell.setAttribute("aria-sort", state.direction === "desc" ? "descending" : "ascending");
    const button = node("button", "header-button", column.name);
    button.type = "button";
    button.dataset.column = column.name;
    if (column.keyOrder) {
      const key = node("span", "key-label", "PK");
      key.title = "Primary key";
      button.append(key);
    } else if (column.unique) {
      const uq = node("span", "key-label uq-label", "UQ");
      uq.title = "Unique";
      button.append(uq);
    }
    if (column.reference) {
      const fk = node("span", "key-label fk-label", "FK");
      fk.title = `References ${column.reference}`;
      button.append(fk);
    }
    button.append(node("span", "sort-marker", sorted ? (state.direction === "desc" ? "↓" : "↑") : "↕"));
    button.addEventListener("click", () => changeSort(column.name));
    cell.append(button, node("span", "field-type", column.type));
    header.append(cell);
  }

  const body = table.createTBody();
  if (!page.rows.length) {
    const cell = body.insertRow().insertCell();
    cell.colSpan = page.columns.length + 1;
    cell.className = "empty-cell";
    const message = node("div", "empty-state");
    if (state.search) {
      showMessage(message, "No matching records", "Try another search or clear the search field.");
    } else {
      showMessage(message, "This table is empty", "Records will appear here when the table contains data.");
    }
    cell.append(message);
  }
  page.rows.forEach((values, index) => {
    const row = body.insertRow();
    const number = state.offset + index + 1;
    const control = node("button", "row-button", String(number));
    control.type = "button";
    control.title = `Inspect record ${number}`;
    control.setAttribute("aria-label", control.title);
    control.addEventListener("click", () => inspectRecord(number, page.columns, values));
    const indexCell = node("td", "row-index");
    indexCell.append(control);
    row.append(indexCell);
    for (const value of values) {
      const cell = row.insertCell();
      cell.append(node("span", value === null ? "cell null" : "cell", value ?? "NULL"));
    }
  });
  return table;
}

function schemaView(page) {
  const wrapper = node("div", "schema-view");
  const table = dataTable();
  const header = table.createTHead().insertRow();
  for (const label of ["Column", "Data type", "Nullable", "Default", "Reference"]) header.append(headerCell(label));
  const body = table.createTBody();
  for (const column of page.columns) {
    const row = body.insertRow();
    const name = node("td", "schema-value", column.name);
    if (column.keyOrder) {
      const key = node("span", "field-type key-label", "PK");
      key.title = "Primary key";
      name.append(key);
    }
    if (column.unique) {
      const uq = node("span", "field-type key-label uq-label", "UQ");
      uq.title = "Unique";
      name.append(uq);
    }
    const refCell = node("td", "schema-value schema-muted");
    if (column.reference) {
      const targetTable = state.tables.find((t) => t.id === column.referenceTableId);
      if (targetTable) {
        const link = node("button", "fk-link", column.reference);
        link.type = "button";
        link.title = `Jump to ${targetTable.schema}.${targetTable.name}`;
        link.addEventListener("click", () => selectTable(targetTable));
        refCell.append(link);
      } else {
        refCell.textContent = column.reference;
      }
    } else {
      refCell.textContent = "—";
    }
    row.append(name, node("td", "schema-value", column.type),
      node("td", "", column.nullable ? "Yes" : "No"), node("td", "schema-value schema-muted", column.definition || "—"), refCell);
  }
  wrapper.append(table);

  if (page.indexes && page.indexes.length) {
    const idxHeading = node("h3", "section-subhead", `Indexes (${page.indexes.length})`);
    const idxTable = node("table", "data-table");
    idxTable.setAttribute("aria-label", `${state.table.name} indexes`);
    const ih = idxTable.createTHead().insertRow();
    for (const label of ["Name", "Columns", "Kind"]) ih.append(headerCell(label));
    const ib = idxTable.createTBody();
    for (const idx of page.indexes) {
      const r = ib.insertRow();
      const kind = idx.primary ? "Primary" : idx.unique ? "Unique" : "Index";
      r.append(
        node("td", "schema-value", idx.name),
        node("td", "schema-value", (idx.columns || []).join(", ")),
        node("td", "", kind),
      );
    }
    wrapper.append(idxHeading, idxTable);
  }

  if (page.checks && page.checks.length) {
    const chkHeading = node("h3", "section-subhead", `Check constraints (${page.checks.length})`);
    const chkTable = node("table", "data-table");
    chkTable.setAttribute("aria-label", `${state.table.name} check constraints`);
    const ch = chkTable.createTHead().insertRow();
    for (const label of ["Name", "Definition"]) ch.append(headerCell(label));
    const cb = chkTable.createTBody();
    for (const chk of page.checks) {
      const r = cb.insertRow();
      r.append(
        node("td", "schema-value", chk.name),
        node("td", "schema-value schema-muted", chk.definition),
      );
    }
    wrapper.append(chkHeading, chkTable);
  }
  return wrapper;
}

function renderPage() {
  const { page, loading, error, view } = state;
  const records = view === "records";
  byId("records-tab").setAttribute("aria-pressed", String(records));
  byId("columns-tab").setAttribute("aria-pressed", String(!records));
  byId("column-count").textContent = page ? String(page.columns.length) : "";
  byId("record-search").hidden = !records;
  byId("export-controls").hidden = !records;
  byId("export-csv").disabled = loading || !page?.rows?.length;
  byId("export-json").disabled = loading || !page?.rows?.length;
  byId("paging").hidden = !records;
  byId("previous").disabled = loading || !page || state.offset === 0;
  byId("next").disabled = loading || !page?.hasMore;
  byId("limit").disabled = loading;
  byId("range").textContent = loading ? "Loading…" : recordRange(page);

  const data = byId("data");
  data.setAttribute("aria-busy", String(loading));
  const focusedColumn = document.activeElement?.dataset.column;
  if (!loading && page && !error) {
    if (!records && page.columns.length) {
      data.replaceChildren(schemaView(page));
      return;
    }
    if (records) {
      const table = recordsTable(page);
      data.replaceChildren(table);
      if (focusedColumn) {
        const button = [...table.querySelectorAll(".header-button")].find((item) => item.dataset.column === focusedColumn);
        button?.focus({ preventScroll: true });
      }
      return;
    }
  }
  if (loading && page && data.firstElementChild?.matches("table, .schema-view")) return;

  const message = node("div", "empty-state");
  if (loading) {
    showMessage(message, "Loading table…");
  } else if (error) {
    showMessage(message, "Could not load the table", error, loadPage);
  } else {
    showMessage(message, "No columns");
  }
  data.replaceChildren(message);
}

function recordRange(page) {
  if (!page) return "";
  const total = typeof page.totalCount === "number" ? page.totalCount : null;
  if (!page.rows.length) return total === 0 ? "0 records" : "0 records";
  const first = state.offset + 1;
  const last = state.offset + page.rows.length;
  const suffix = total !== null ? ` of ${total.toLocaleString()}` : "";
  if (first === last) return `Record ${first}${suffix}`;
  return `${first}–${last}${suffix} records`;
}

function inspectRecord(number, columns, values) {
  byId("record-title").textContent = `Record ${number}`;
  byId("record-table").textContent = `${state.table.schema}.${state.table.name}`;
  byId("copy-status").textContent = "";
  const fields = byId("record-fields");
  fields.replaceChildren();
  columns.forEach((column, index) => {
    const field = node("div", "record-field");
    const value = values[index];
    field.append(node("dt", "", column.name), node("dd", value === null ? "null" : "", value ?? "NULL"));
    fields.append(field);
  });
  recordJSON = JSON.stringify(Object.fromEntries(columns.map((column, index) => [column.name, values[index]])), null, 2);
  byId("record-dialog").showModal();
}

function downloadFile(filename, mime, content) {
  const blob = new Blob([content], { type: mime });
  const url = URL.createObjectURL(blob);
  const link = document.createElement("a");
  link.href = url;
  link.download = filename;
  link.click();
  setTimeout(() => URL.revokeObjectURL(url), 1000);
}

function exportCurrentJSON() {
  if (!state.page || !state.table) return;
  const records = state.page.rows.map((values) =>
    Object.fromEntries(state.page.columns.map((col, idx) => [col.name, values[idx]])),
  );
  downloadFile(`${state.table.name}.json`, "application/json", JSON.stringify(records, null, 2) + "\n");
}

function escapeCSV(val) {
  if (val === null || val === undefined) return "";
  const str = String(val);
  if (/[",\n\r]/.test(str)) return `"${str.replaceAll('"', '""')}"`;
  return str;
}

function exportCurrentCSV() {
  if (!state.page || !state.table) return;
  const header = state.page.columns.map((col) => escapeCSV(col.name)).join(",");
  const rows = state.page.rows.map((values) => values.map(escapeCSV).join(","));
  downloadFile(`${state.table.name}.csv`, "text/csv;charset=utf-8", [header, ...rows].join("\n") + "\n");
}

function initTheme() {
  const saved = localStorage.getItem("quartz-panel-theme");
  const prefersDark = window.matchMedia?.("(prefers-color-scheme: dark)").matches;
  applyTheme(saved || (prefersDark ? "dark" : "light"));
}

function applyTheme(theme) {
  document.documentElement.dataset.theme = theme;
  byId("theme-toggle").textContent = theme === "dark" ? "☀ Light" : "☾ Dark";
}

byId("theme-toggle").addEventListener("click", () => {
  const next = document.documentElement.dataset.theme === "dark" ? "light" : "dark";
  localStorage.setItem("quartz-panel-theme", next);
  applyTheme(next);
});
byId("table-search").addEventListener("input", renderNavigation);
byId("menu").addEventListener("click", () => showSidebar(!byId("sidebar").classList.contains("open")));
byId("refresh").addEventListener("click", loadTables);
byId("migrations-nav").addEventListener("click", openMigrations);
byId("records-tab").addEventListener("click", () => { state.view = "records"; renderPage(); });
byId("columns-tab").addEventListener("click", () => { state.view = "columns"; renderPage(); });
byId("export-csv").addEventListener("click", exportCurrentCSV);
byId("export-json").addEventListener("click", exportCurrentJSON);
byId("row-search").addEventListener("input", (event) => {
  clearTimeout(searchTimer);
  searchTimer = setTimeout(() => {
    state.search = event.target.value.trim();
    state.offset = 0;
    loadPage();
  }, 220);
});
byId("limit").addEventListener("change", (event) => {
  state.limit = Number(event.target.value);
  state.offset = 0;
  loadPage();
});
byId("previous").addEventListener("click", () => { state.offset = Math.max(0, state.offset - state.limit); loadPage(); });
byId("next").addEventListener("click", () => { state.offset += state.limit; loadPage(); });
byId("copy-record").addEventListener("click", async () => {
  try {
    await navigator.clipboard.writeText(recordJSON);
    byId("copy-status").textContent = "Copied to clipboard";
  } catch {
    byId("copy-status").textContent = "Could not access the clipboard";
  }
});

initTheme();
showMessage(byId("message"), "Loading database…");
loadTables();
