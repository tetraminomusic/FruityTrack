"use strict";

const $ = (id) => document.getElementById(id);
let state;
let pollTimer;
let exited = false;
let pluginsOnly = false;
let studioProjects = [];
let autoProject = "";
let refreshingWindows = false;
let browsing = false;
let updateServer = "";
let updateVersion = "";
let updating = false;
let resultPage = 0;
let messagePages = [];
let textPage = 0;

async function request(path, data) {
  const options = data === undefined ? {} : {
    method: "POST",
    headers: {"Content-Type": "application/json"},
    body: JSON.stringify(data),
  };
  const response = await fetch("api/" + path, options);
  const payload = await response.json();
  if (!response.ok) throw new Error(payload.error || "Действие не выполнено.");
  return payload;
}

function announce(message) {
  $("announce").textContent = message;
}

function showError(message) {
  $("error").hidden = !message;
  $("error-message").textContent = message || "";
  $("show-error").hidden = !message || $("error-message").scrollWidth <= $("error-message").clientWidth;
}

function action(button, handler) {
  $(button).addEventListener("click", async () => {
    try {
      showError("");
      await handler();
    } catch (error) {
      showError(error.message);
    }
  });
}

function updateStatus(next) {
  const oldPhase = state?.phase;
  state = next;
  const panel = {preparing: "setup", reading: "capture", installing: "setup", automating: "processing"}[state.phase] || state.phase;
  for (const id of ["setup", "capture", "processing", "done"]) {
    $(id).hidden = id !== panel;
  }
  for (const step of document.querySelectorAll("[data-step]")) {
    const current = step.dataset.step === (panel === "processing" ? "done" : panel);
    if (current) step.setAttribute("aria-current", "step");
    else step.removeAttribute("aria-current");
  }
  if (state.error || oldPhase !== state.phase) showError(state.error);
  $("encoder-hint").hidden = state.mp3;
  $("encoder-hint").textContent = state.phase === "installing"
    ? state.progress : "Для MP3 требуется FFmpeg.";
  $("install-ffmpeg").hidden = state.mp3 || !state.ffmpeg_available;
  $("install-ffmpeg").disabled = state.phase !== "setup";
  $("reveal-last").hidden = !state.last_archive;
  $("reveal-last").title = state.last_archive || "";
  for (const option of $("format").options) option.disabled = !state.mp3 && option.value !== "wav";
  if (!state.mp3) $("format").value = "wav";
  const autoExport = state.phase === "automating";
  const working = autoExport || ["preparing", "reading", "processing", "installing"].includes(state.phase);
  const mac = state.platform === "darwin";
  const windows = state.platform === "windows";
  const studioSupported = mac || windows;
  $("prepare").disabled = working || !studioSupported || !$("window").value;
  $("automatic").hidden = !windows;
  $("automatic").disabled = $("prepare").disabled;
  $("setup-midi").hidden = !windows;
  $("prepare").classList.toggle("primary", !windows);
  $("prepare").classList.toggle("secondary", windows);
  $("inspect").disabled = working;
  $("prepare").textContent = windows ? "Вручную" : "Подготовить мультитрек →";
  $("inspect").textContent = state.phase === "preparing" && pluginsOnly ? "Читаю проект…" : "Только плагины";
  $("refresh").disabled = !studioSupported || working;
  $("browse").disabled = !studioSupported || working;
  $("browse-destination").disabled = !studioSupported || working;
  $("live-step").hidden = state.platform !== "windows";
  if (mac) {
    $("render").textContent = "Перейти в FL Studio";
    $("wav-instructions").textContent = "Перейдите в FL Studio, нажмите ⌘R и вставьте путь ниже в поле имени файла.";
  }
  $("processing-title").textContent = autoExport ? "Автоэкспорт FL Studio" : "Сборка пакета";
  $("cancel-automatic").hidden = !autoExport;
  $("cancel-automatic").disabled = autoExport && state.progress === "Останавливаю автоэкспорт…";
  $("processing-text").textContent = autoExport
    ? "Оставьте FL Studio на переднем плане до завершения экспорта."
    : pluginsOnly
    ? "Извлекаем настройки из сохранённого FLP."
    : "Проверяем каждый WAV и извлекаем сохранённые настройки плагинов.";
  $("exit").disabled = working;
  $("render").disabled = working;
  $("reset-capture").disabled = working;
  if (oldPhase === "setup" || oldPhase === "preparing") $("confirmed").checked = false;
  $("finish").disabled = working || !$("confirmed").checked;
  $("live").disabled = working || Boolean(state.job?.live_selection);
  $("live-result").textContent = state.phase === "reading" ? "Читаю параметры через MIDI…" :
    state.job?.live_selection ? "Параметры сохранены." : "";
  $("progress").textContent = state.progress || "";
  const job = state.job;
  $("active-project").hidden = !job || state.phase === "done";
  if (job) {
    $("active-name").textContent = job.project_name;
    const span = job.live_selection || job.saved_selection;
    $("selection").textContent = span
      ? job.fl_version + " · " + span.start_tick + "–" + span.end_tick_exclusive + " тиков"
      : job.fl_version + " · подтвердите диапазон в диалоге рендера";
    $("raw-path").value = job.raw_path;
    $("bones-path").value = job.bones_path;
  }
  if (state.report && oldPhase !== "done") {
    const report = state.report;
    $("done-archive").value = $("done-archive").title = report.archive_path || "";
    const renderIncluded = report.render_mode !== "saved_flp_plugin_report";
    $("done-summary").hidden = !renderIncluded;
    $("done-summary").textContent = renderIncluded
      ? `Сохранено стемов: ${report.kept}. Исключено по тишине: ${report.excluded}.` : "";
    const pluginSummary = $("plugin-summary");
    pluginSummary.hidden = !report.plugins;
    if (report.plugins) {
      const {instances, structured, partial, raw, missing} = report.plugins;
      pluginSummary.textContent = `Плагины: ${instances}. Разобрано по полям: ${structured}, частично: ${partial}, двоичное состояние: ${raw}, без сохранённого состояния: ${missing}.`;
    }
    showResultPage(0);
    announce(renderIncluded ? $("done-summary").textContent : pluginSummary.textContent);
  }
  clearTimeout(pollTimer);
  if (working) pollTimer = setTimeout(() => refreshStatus().catch((e) => showError(e.message)), 700);
}

function showPageControls(id, page, count) {
  $(`${id}-pages`).hidden = count < 2;
  $(`${id}-page`).textContent = `${page + 1} / ${count}`;
  $(`previous-${id}-page`).disabled = page === 0;
  $(`next-${id}-page`).disabled = page + 1 >= count;
}

function showResultPage(page) {
  const stems = state.report?.stems || [];
  const pageSize = 6;
  resultPage = page;
  const list = $("results");
  list.replaceChildren();
  for (const stem of stems.slice(page * pageSize, (page + 1) * pageSize)) {
    const row = document.createElement("div");
    const name = document.createElement("span");
    const peak = document.createElement("span");
    row.className = "result";
    name.textContent = name.title = stem.fl_render_filename;
    peak.textContent = stem.excluded_reason ? "Исключён" : stem.sample_peak_dbfs.toFixed(1) + " dBFS";
    row.append(name, peak);
    list.append(row);
  }
  showPageControls("result", page, Math.ceil(stems.length / pageSize));
}

function showTextPage(page) {
  textPage = page;
  $("dialog-text").textContent = messagePages[page];
  showPageControls("text", page, messagePages.length);
}

function showMessage(title, text) {
  $("text-title").textContent = title;
  messagePages = text.replace(/\s+/gu, " ").trim().match(/.{1,540}(?:\s|$)|.{1,540}/gu) || [""];
  showTextPage(0);
  $("text-dialog").showModal();
}

async function refreshStatus() {
  updateStatus(await request("status"));
}

async function refreshWindows() {
  if (refreshingWindows) return;
  refreshingWindows = true;
  try {
    updateWindows(await request("windows") || []);
  } finally {
    refreshingWindows = false;
  }
}

function updateWindows(windows) {
  const selected = $("window").value;
  studioProjects = windows;
  const select = $("window");
  select.replaceChildren();
  if (!windows.length) select.append(new Option("FL Studio не найдена", ""));
  for (const window of windows) select.append(new Option(window.title, window.id));
  if (windows.some((window) => window.id === selected)) select.value = selected;
  $("windows-hint").textContent = windows.length
    ? "FruityTrack проверяет проект выбранного окна."
    : "Откройте проект в FL Studio или выберите FLP для разбора.";
  fillProjectFromWindow(false);
  $("prepare").disabled = !windows.length || state.phase !== "setup";
  $("automatic").disabled = $("prepare").disabled;
}

function fillProjectFromWindow(changed) {
  const match = studioProjects.find((item) => item.id === $("window").value);
  const field = $("project");
  const hint = $("project-hint");
  const choices = $("project-candidates");
  const previous = autoProject;
  autoProject = match?.project || "";
  if (changed || !field.value || field.value === previous) field.value = autoProject;
  choices.replaceChildren();
  choices.hidden = !match?.choices?.length;
  if (!choices.hidden) {
    choices.append(new Option("Выбрать из недавних проектов…", ""));
    for (const path of match.choices) choices.append(new Option(path, path));
  }
  hint.hidden = !match;
  hint.textContent = autoProject && field.value === autoProject
    ? "FLP найден по открытому проекту."
    : choices.hidden
      ? "Сохраните проект и обновите список. Если путь не появится, выберите FLP вручную."
      : "Укажите нужный файл среди найденных путей.";
}


async function copyPath(id) {
  const input = $(id);
  input.focus();
  input.select();
  try {
    await navigator.clipboard.writeText(input.value);
    announce("Путь скопирован");
  } catch {
    announce(`Нажмите ${state?.platform === "darwin" ? "⌘C" : "Ctrl+C"}, чтобы скопировать выделенный путь`);
  }
}

$("export-form").addEventListener("submit", async (event) => {
  event.preventDefault();
  pluginsOnly = event.submitter?.id === "inspect";
  const payload = Object.fromEntries(new FormData(event.currentTarget).entries());
  payload.mode = pluginsOnly ? "plugins" : event.submitter?.id === "automatic" ? "automatic" : "multitrack";
  $("prepare").disabled = true;
  $("automatic").disabled = true;
  $("inspect").disabled = true;
  showError("");
  try {
    await request("prepare", payload);
    await refreshStatus();
  } catch (error) {
    $("prepare").disabled = !$("window").value;
    $("automatic").disabled = $("prepare").disabled;
    $("inspect").disabled = false;
    showError(error.message);
  }
});
$("confirmed").addEventListener("change", () => {
  $("finish").disabled = state?.phase !== "capture" || !$("confirmed").checked;
});
$("window").addEventListener("change", () => fillProjectFromWindow(true));
$("project-candidates").addEventListener("change", (event) => {
  if (event.currentTarget.value) $("project").value = event.currentTarget.value;
});
action("refresh", refreshWindows);
window.addEventListener("focus", () => {
  if (state?.phase === "setup" && !browsing && !exited) {
    refreshWindows().catch((error) => showError(error.message));
  }
});
action("browse", async () => {
  browsing = true;
  $("browse").disabled = true;
  try {
    const {path} = await request("browse", {});
    if (path) $("project").value = path;
  } finally {
    browsing = false;
    $("browse").disabled = false;
  }
});
action("browse-destination", async () => {
  const button = $("browse-destination");
  browsing = true;
  button.disabled = true;
  try {
    const {path} = await request("browse-destination", {initial: $("destination").value});
    if (path) $("destination").value = path;
  } finally {
    browsing = false;
    button.disabled = false;
  }
});
action("install-ffmpeg", async () => {
  await request("install-ffmpeg", {});
  await refreshStatus();
});
action("reveal-last", () => request("reveal-last", {}));
action("copy-wav", () => copyPath("raw-path"));
action("copy-bones", () => copyPath("bones-path"));
action("render", async () => {
  await copyPath("raw-path");
  await request("render", {});
});
action("live", async () => {
  await request("live", {});
  await refreshStatus();
});
action("finish", async () => {
  await request("finish", {confirmed: $("confirmed").checked});
  await refreshStatus();
});
action("cancel-automatic", async () => {
  await request("auto/cancel", {});
  await refreshStatus();
});
for (const id of ["reveal", "reveal-done"]) action(id, () => request("reveal", {}));
for (const id of ["reset-capture", "reset-done"]) {
  action(id, async () => {
    await request("reset", {});
    await refreshStatus();
    await refreshWindows();
  });
}
action("exit", async () => {
  await request("exit", {});
  exited = true;
  clearTimeout(pollTimer);
  $("exit").disabled = true;
  document.querySelector("main").textContent = "FruityTrack закрыт. Эту вкладку можно закрыть.";
});

function showUpdateStatus(message) {
  $("update-status").hidden = !message;
  $("update-status").textContent = $("update-status").title = message;
}

function showUpdateVersion(version = "", notes = "") {
  updateVersion = version;
  $("update-notes").hidden = !notes;
  $("update-notes").textContent = notes;
  $("show-update-notes").hidden = !notes;
  $("download-update").hidden = !version;
}

async function updateAction(operation) {
  if (updating) return;
  updating = true;
  for (const id of ["update-server", "save-update-server", "suggest-update-server", "check-update", "download-update"]) {
    $(id).disabled = true;
  }
  try {
    await operation();
  } catch (error) {
    showUpdateStatus(error.message);
  } finally {
    updating = false;
    for (const id of ["update-server", "save-update-server", "suggest-update-server", "download-update"]) $(id).disabled = false;
    $("check-update").disabled = !updateServer;
  }
}

async function saveUpdateServer(address) {
  const {server} = await request("update/settings", {server: address});
  updateServer = server;
  $("update-server").value = server;
  showUpdateVersion();
  showUpdateStatus(server ? "Сервер сохранён." : "Обновления отключены.");
}

$("update-settings").addEventListener("submit", (event) => {
  event.preventDefault();
  updateAction(() => saveUpdateServer($("update-server").value));
});
$("suggest-update-server").addEventListener("click", () => {
  updateAction(() => saveUpdateServer(state.suggested_update_server));
});
$("check-update").addEventListener("click", () => updateAction(async () => {
  showUpdateVersion();
  showUpdateStatus("Проверяю версию…");
  const result = await request("update/check", {});
  if (result.available) {
    showUpdateVersion(result.version, result.notes);
    showUpdateStatus(`Доступна версия ${result.version}.`);
  } else {
    showUpdateStatus("Обновлений для этой версии нет.");
  }
}));
$("download-update").addEventListener("click", () => updateAction(async () => {
  showUpdateStatus("Скачиваю и проверяю ZIP…");
  const result = await request("update/download", {version: updateVersion});
  const folder = result.warning ? ` ${result.warning}` : "";
  showUpdateStatus(`ZIP готов. Распакуйте его и замените текущую сборку.${folder} ${result.path}`);
}));

$("show-updates").addEventListener("click", () => $("updates-dialog").showModal());
$("show-midi").addEventListener("click", () => $("midi-dialog").showModal());
$("setup-midi").addEventListener("click", () => $("midi-dialog").showModal());
$("show-error").addEventListener("click", () => showMessage("Ошибка", $("error-message").textContent));
$("show-update-notes").addEventListener("click", () => showMessage("Описание версии", $("update-notes").textContent));
$("previous-result-page").addEventListener("click", () => showResultPage(resultPage - 1));
$("next-result-page").addEventListener("click", () => showResultPage(resultPage + 1));
$("previous-text-page").addEventListener("click", () => showTextPage(textPage - 1));
$("next-text-page").addEventListener("click", () => showTextPage(textPage + 1));
window.addEventListener("resize", () => {
  if (!$("error").hidden) showError($("error-message").textContent);
});

async function init() {
  await refreshStatus();
  if (!exited) {
    updateServer = state.update_server || "";
    $("update-server").value = updateServer;
    $("check-update").disabled = !updateServer;
    $("suggest-update-server").hidden = !state.suggested_update_server;
    if (!$("destination").value) $("destination").value = state.destination;
    await refreshWindows();
  }
}
init().catch((error) => showError(error.message));
