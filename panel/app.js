"use strict";
const $ = (id) => document.getElementById(id);
const art = {
  history: "M3 11a9 9 0 1 1 2 7M3 5v6h6M12 7v5l3 2",
  accounts:
    "M3 20v-2a5 5 0 0 1 5-5h3a5 5 0 0 1 5 5v2M14 7a4 4 0 1 1-8 0 4 4 0 0 1 8 0M17 4q6 3 0 6M18 14q4 1 3 6",
  plans: "M4 5h16v16H4zM8 3v4M16 3v4M4 10h16M8 15h3M8 18h6",
  storage: "M3 5a9 3 0 1 0 18 0 9 3 0 1 0-18 0v7a9 3 0 0 0 18 0V5M3 12v7a9 3 0 0 0 18 0v-7",
  vault: "M4 4h16v16H4zM7 12a5 5 0 1 0 10 0 5 5 0 1 0-10 0M12 9v6m-3-3h6",
  activity: "M2 12h5l3-9 4 18 3-9h5",
  hooks:
    "M9 5H6a3 3 0 0 0-3 3v1a3 3 0 0 0 3 3h12a3 3 0 1 1 0 6h-3M9 5a2 2 0 1 0 4 0 2 2 0 1 0-4 0M11 18a2 2 0 1 0 4 0 2 2 0 1 0-4 0",
  queue: "M4 5h16M4 11h10M4 17h7M17 14l5 4-5 4z",
  policy: "M4 6h8m4 0h4M4 18h4m4 0h8M14 4v4M10 16v4M4 12h3m4 0h9M9 10v4",
  lock: "M5 10h14v11H5zM8 10V7a4 4 0 0 1 8 0v3M12 14v3",
  plus: "M12 5v14M5 12h14",
  folder: "M3 5h7l2 3h9v12H3z",
  box: "M3 8l9-5 9 5v8l-9 5-9-5zM3 8l9 5 9-5M12 13v8M7.5 5.5l9 5",
  server: "M4 4h16v7H4zM4 13h16v7H4zM7.5 7.5h.01M7.5 16.5h.01M11 7.5h6M11 16.5h6",
  bucket: "M4 6a8 3 0 0 0 16 0 8 3 0 0 0-16 0l2 13a6 2 0 0 0 12 0l2-13M5 12q7 4 14 0",
  file: "M6 3h8l4 4v14H6zM14 3v5h4",
  arrow: "M5 12h14m-6-6 6 6-6 6",
  check: "M4 12l5 5L20 6",
  forward: "M3 6h13v6M3 6v12h7M3 7l6.5 5L16 7M12 17h10m-4-4 4 4-4 4",
  mail: "M3 5h18v14H3zM3 6l9 7 9-7",
  dns: "M3 12a9 9 0 1 1 18 0 9 9 0 1 1-18 0M3 12h18M12 3q-8 9 0 18 8-9 0-18",
  cron: "M3 12a9 9 0 1 1 18 0 9 9 0 1 1-18 0M12 7v5l4 2",
  ftp: "M3 7h17m-4-4 4 4-4 4M21 17H4l4 4m-4-4 4-4",
  database: "M4 6a8 3 0 0 0 16 0 8 3 0 0 0-16 0v12a8 3 0 0 0 16 0V6M4 12a8 3 0 0 0 16 0",
  down: "M12 3v12m-5-5 5 5 5-5M4 16v4h16v-4",
  chevron: "M6 9l6 6 6-6",
  bin: "M4 7h16M9 7V4h6v3M6 7l1 13h10l1-13",
  copy: "M8 8h12v12H8zM16 8V4H4v12h4",
  shield: "M12 3l8 3v6c0 5-3.5 8-8 9-4.5-1-8-4-8-9V6zM9 12l2 2 4-4",
  moon: "M20 14A8 8 0 1 1 10 4a7 7 0 0 0 10 10z",
  half: "M12 3a9 9 0 1 0 0 18 9 9 0 0 0 0-18M12 7v5H8",
  hand: "M10 11V5a2 2 0 1 1 4 0v5l4 1a2.500 2.500 0 0 1 2 3l-1 4a4 4 0 0 1-4 3h-2a5 5 0 0 1-4-2l-4-5q2-3 5 0z",
  problem: "M12 7v6M12 17h.01M12 3a9 9 0 1 0 0 18 9 9 0 0 0 0-18",
  clock: "M12 3a9 9 0 1 0 0 18 9 9 0 0 0 0-18M12 7v5l3 2",
  alert: "M12 6v7M12 17h.01",
  site: "M3 5h18v14H3zM3 9h18M6 7h.01M8.5 7h.01",
};
function icon(key) {
  const svg = document.createElementNS("http://www.w3.org/2000/svg", "svg");
  svg.setAttribute("viewBox", "0 0 24 24");
  svg.setAttribute("aria-hidden", "true");
  const p = document.createElementNS(svg.namespaceURI, "path");
  p.setAttribute("d", art[key]);
  svg.append(p);
  return svg;
}
function el(tag, cls, ...children) {
  const item = document.createElement(tag);
  item.className = cls;
  item.append(...children);
  return item;
}
const div = (cls, ...kids) => el("div", cls, ...kids);
function btn(label, run, cls = "", symbol = "") {
  const b = el("button", cls, label);
  b.type = "button";
  if (symbol) b.prepend(icon(symbol));
  // A second click waits for the first one. The button is not disabled for
  // that, because a disabled button loses the keyboard.
  b.onclick = async () => {
    if (b.getAttribute("aria-disabled")) return;
    b.setAttribute("aria-disabled", "true");
    $("body").querySelector(".window-problem")?.remove();
    try {
      await run();
    } catch (e) {
      report(e);
    } finally {
      b.removeAttribute("aria-disabled");
    }
  };
  return b;
}
const when = (time) =>
  !time || time.startsWith("0001")
    ? t("never")
    : new Date(time).toLocaleString(locale, { dateStyle: "medium", timeStyle: "short", hourCycle: "h23" });
function bytes(n) {
  let i = 0;
  while (n >= 1024 && i < 5) {
    n /= 1024;
    i++;
  }
  return (
    n.toLocaleString(locale, { maximumFractionDigits: 1 }) +
    "\u00a0" +
    ["B", "KiB", "MiB", "GiB", "TiB", "PiB"][i]
  );
}
const labels = {
  restoreMissing: t("create_missing_account"),
  compact: t("reclaim_storage"),
  sync: t("sync_copies"),
  index: t("refresh_catalogue"),
  check: t("integrity_check"),
  backup: t("on_demand_backup"),
  scheduled: t("scheduled_backup"),
  clone: t("clone_account"),
  copy: t("restore_a_copy"),
  previewFiles: t("preview_file_restore"),
  applyFiles: t("restore_to_original_location"),
  undoFiles: t("undo_file_restore"),
  download: t("prepare_download"),
  downloadArchive: t("prepare_archive"),
  downloadDatabase: t("download_database_dump"),
  restoreDatabase: t("restore_database_copy"),
  restoreDatabaseInPlace: t("replace_database"),
  undoDatabase: t("undo_database_replacement"),
  restoreDBUser: t("restore_database_user"),
  undoDBUser: t("undo_database_permissions"),
  prepareMail: t("read_mailbox_backup"),
  restoreMail: t("recover_messages"),
  restoreForwarders: t("restore_email_forwarders"),
  undoForwarders: t("undo_forwarding_changes"),
  restoreMailRules: t("restore_mail_rules"),
  undoMailRules: t("undo_mail_rule_changes"),
  restoreDNS: t("restore_dns_records"),
  undoDNS: t("undo_dns_restore"),
  restoreCron: t("restore_cron_jobs"),
  undoCron: t("undo_cron_restore"),
  restoreSSL: t("install_ssl_certificate"),
  undoSSL: t("undo_ssl_restore"),
  restoreMailbox: t("restore_mailbox_settings"),
  undoMailbox: t("undo_quota_change"),
  restoreFTP: t("restore_ftp_account"),
  undoFTP: t("undo_ftp_settings"),
};
const uidText = (uid) => t("uid", { uid: String(uid) });
const jobTitle = (j) => (j.PrepareSwap ? t("prepare_database_replacement") : j.PlanName || labels[j.Action]);
const tabs = {
  accounts: t("accounts"),
  history: t("backups"),
  plans: t("backup_jobs"),
  activity: t("activity"),
  queue: t("queue"),
  storage: t("storage"),
  policy: t("settings"),
  vault: t("recovery_vault"),
};
// When the account was read, and the page that shows it.
let asked = 0,
  drawn;
let sessionToken = "",
  sessionTimer;
let accounts = [],
  others = 0,
  departed,
  active,
  state,
  tab = "",
  timer,
  revision = 0,
  browseID = 0;
const isAdmin = () => active?.Role === "Administrator";
const inProgress = (j) => ["Running", "Queued", "Retrying"].includes(j.State);
const working = () =>
  state?.Jobs?.find(
    (j) =>
      j.State === "Running" || j.Hooks?.some((run) => run.Status === "Running" || run.Status === "Waiting"),
  ) || state?.Jobs?.find(inProgress);
const setupTabs = ["accounts", "plans", "storage"];
const adminTabs = ["policy", "plans", "vault", "queue", "storage"];
async function api(Action, data = {}, Account = active?.Name) {
  const response = await fetch(location.pathname, {
    method: "POST",
    headers: { "Content-Type": "application/json", "X-TheBackup": "1" },
    body: JSON.stringify({ Action, Account, ...data, Session: sessionToken || undefined }),
  }).catch(() => {
    throw Object.assign(new Error(t("no_connection")), { offline: true });
  });
  const type = response.headers.get("Content-Type") || "";
  // The service never sends a page. This one is the sign-in page of cPanel.
  if (type.startsWith("text/html") && [200, 401, 403].includes(response.status))
    throw Object.assign(new Error(t("signed_out")), { signedOut: true, status: 401 });
  if (response.status === 428) {
    const required = await response.json();
    if (required.Security) {
      requestFactor(required.Security);
      const error = new Error(t("verification_required"));
      error.locked = true;
      throw error;
    }
    if (required.Privacy) {
      const error = new Error(t("review_the_current_user_notices_to"));
      error.privacy = required.Privacy;
      throw error;
    }
    const error = new Error(t("review_all_restore_conditions_before_continuing"));
    error.review = required;
    throw error;
  }
  if (!response.ok) {
    // The service answers in plain text. Anything else is a page from cPanel.
    const reason = type.startsWith("text/plain") && said((await response.text()).trim());
    const error = new Error(reason || t("request_failed_refresh_the_page_to", { status: response.status }));
    error.status = response.status;
    // An update starts the service again. That is over in a moment.
    error.offline = reason === said("The backup service is unavailable.");
    throw error;
  }
  return response.json();
}
function notice(text = "", bad = false, ...more) {
  $("notice").className = bad ? "bad" : "";
  if (!text) return $("notice").replaceChildren();
  const close = btn("×", () => notice(), "close");
  close.ariaLabel = t("close");
  $("notice").replaceChildren(div("", text, ...more), close);
}
function clearAccount(err) {
  clearTimeout(timer);
  revision++;
  // Never leave a previous account or modal visible behind an access prompt.
  browseID++;
  accounts = [];
  active = undefined;
  state = {};
  tab = filterName = "";
  filterState = "all";
  shownAccounts = listStep;
  selected.clear();
  $("dialog").close();
  for (const id of ["body", "view", "nav", "subnav", "security", "role", "account"]) $(id).replaceChildren();
  $("account").hidden = true;
  document.title = t("access_denied") + " · TheBackup";
  if (err && !err.signedOut) err.message = t("account_access_is_no_longer_available");
}
// A refused feature says nothing about the account. Reading the account does.
const checkAccess = (name) =>
  api("status", {}, name).catch((error) => {
    if (active?.Name !== name || ![401, 403].includes(error.status)) return;
    clearAccount(error);
    notice(error.message, true);
  });
const signIn = () => btn(t("sign_in_again"), () => top.location.reload(), "link");
let offline = false;
function report(err) {
  if (err.locked) return;
  if (err.privacy) return requestNotices(err.privacy);
  if (active?.Role === "Reseller" && [401, 403].includes(err.status)) {
    if (err.signedOut) clearAccount(err);
    else checkAccess(active.Name);
  }
  $("view").inert = false;
  $("nav").inert = false;
  $("view").setAttribute("aria-busy", "false");
  // The first answer was an error. Nothing is loading any more.
  $("view").querySelector(".first")?.remove();
  if ($("dialog").open) return windowProblem(err.message, ...(err.signedOut ? [signIn()] : []));
  // The page asks again every few seconds. Do not say the same thing each time,
  // and leave the keyboard on the button.
  const known = offline && $("notice").firstChild?.firstChild?.textContent === err.message;
  offline = !!err.offline;
  if (offline && known) return;
  const again = btn(
    t("refresh"),
    () =>
      leave(() => {
        notice();
        return load();
      }),
    "link",
  );
  notice(err.message, true, err.signedOut ? signIn() : again);
}
// Say it in the window that is open. What somebody typed or chose stays there.
function windowProblem(message, ...more) {
  $("body").querySelector(".window-problem")?.remove();
  const main = $("body").querySelector(".modal-main"),
    foot = $("body").querySelector(".modal-foot");
  const problem = div("why window-problem", el("p", "", message), ...more);
  problem.setAttribute("role", "alert");
  if (main?.getAttribute("aria-busy")) main.replaceWith(problem);
  else if (foot) return foot.before(problem);
  else $("body").append(problem);
  $("body").append(
    div(
      "modal-foot",
      btn(t("close"), () => $("dialog").close()),
    ),
  );
}
// Come back to the same page and account after a refresh. This lasts for the
// browser tab. The service still decides what the user may open.
const viewKey = "thebackup.view";
function lastView() {
  try {
    const { tab: page, account } = JSON.parse(sessionStorage.getItem(viewKey)) || {};
    return { tab: Object.hasOwn(tabs, page) ? page : "", account };
  } catch {
    return {};
  }
}
const currentView = () => ({ tab, account: active?.Name, ask: isCustomer() ? stepOf(ask) : undefined });
function rememberView() {
  const view = currentView();
  try {
    sessionStorage.setItem(viewKey, JSON.stringify(view));
  } catch {
    // Storage can be blocked. The page then opens at its usual start.
  }
  // Every page and every question is one step for the back button.
  if (JSON.stringify(history.state) === JSON.stringify(view)) return;
  if (history.state?.tab && !goingBack) history.pushState(view, "");
  else history.replaceState(view, "");
}
let goingBack = false;
async function goBack(view) {
  if (!view?.tab || !active) return;
  if (unsaved()) {
    // Stay on this page until the question is answered.
    history.pushState(currentView(), "");
    return leave(() => goBack(view));
  }
  goingBack = true;
  try {
    $("dialog").close();
    notice();
    if (view.ask) saveAsk({ account: view.account, ...view.ask });
    if (view.account !== active.Name || !canOpen(view.tab)) return await load(view.account, view.tab);
    tab = view.tab;
    render();
  } finally {
    goingBack = false;
  }
}
async function load(name = active?.Name ?? lastView().account, next = tab || lastView().tab) {
  clearTimeout(timer);
  const seq = ++revision,
    from = tab;
  if (active && name !== active.Name) {
    $("view").inert = true;
    $("nav").inert = true;
  }
  $("view").setAttribute("aria-busy", "true");
  let summary, list, chosen, detail;
  try {
    // The account is known on most visits, so ask for both at the same time.
    const early = name && api("status", {}, name);
    if (early) early.catch(() => {});
    summary = await api("list");
    if (seq !== revision) return;
    list = summary.Accounts || [];
    chosen = list.find((a) => a.Name === name) || list.find((a) => !a.Damaged) || list[0];
    if (chosen && !chosen.Damaged) detail = await (chosen.Name === name ? early : api("status", {}, chosen.Name));
  } catch (error) {
    if (seq !== revision) return;
    if (error.status === 403 && !active && error.message === said("access denied")) return nothingHere();
    if (error.status === 403 || error.status === 401) {
      clearAccount(error);
    }
    throw error;
  }
  if (seq !== revision) return;
  const same = chosen?.Name === active?.Name;
  if (!same) openPoint = allPoints = undefined;
  if (!same && !keepStory) openStory = undefined;
  keepStory = false;
  accounts = list;
  others = summary.Others || 0;
  departed = summary.Deleted;
  active = chosen;
  if (chosen) chosen.PrivacyEnabled = summary.PrivacyEnabled;
  takeState(detail);
  $("view").inert = false;
  $("nav").inert = false;
  // On a slow connection somebody may be on another page by now.
  if (tab === from) tab = next || (accounts.length > 1 ? "accounts" : "history");
  // The form of an account that is gone must not be saved for the next one.
  else if (same && (typing() || unsaved())) return;
  if (!canOpen(tab)) tab = active ? "history" : "accounts";
  accountMenu();
  $("role").textContent = active?.Pilot ? t("pilot") : active?.Role === "Reseller" ? t("reseller") : "";
  if (active?.Pilot) $("security").replaceChildren();
  else redraw(() => securityControls(summary.SecurityEnabled));
  render();
}
function takeState(detail) {
  asked = Date.now();
  state = detail?.State || { Recovery: detail?.Recovery };
  state.Protection = detail?.Protection;
  state.SettingsVersion = detail?.SettingsVersion;
  if (!active) return;
  active.HoldApproval = detail?.HoldApproval;
  active.Rights = detail?.Rights;
  active.Held = !!detail?.Recovery;
}
// Drawing a page again replaces the button that somebody just used. Put the
// keyboard back on the same one.
let held;
const nameOf = (node) => node.ariaLabel || node.textContent;
const namesakes = (place, tag, name) => [...$(place).querySelectorAll(tag)].filter((n) => nameOf(n) === name);
function holdFocus() {
  const node = document.activeElement,
    place = node?.closest("#view, #nav, #subnav, #security")?.id;
  held = place && [place, node.tagName, nameOf(node)];
  held?.push(namesakes(...held).indexOf(node));
}
function giveFocus() {
  if (!held || document.activeElement !== document.body) return;
  // A step of the customer's page is gone once it is answered. Go to the next one.
  const next = namesakes(...held)[held[3]] || document.querySelector("#view .ask h2");
  next?.focus({ preventScroll: true });
}
function redraw(draw) {
  holdFocus();
  draw();
  giveFocus();
}
function render() {
  clearTimeout(timer);
  redraw(drawPage);
}
function drawPage() {
  drawn = undefined;
  if (offline) notice();
  offline = false;
  rememberView();
  $("view").setAttribute("aria-busy", "false");
  renderMenu();
  document.title =
    (active?.Held && tab === "history" ? t("recovery_review") : tabs[tab] || t("accounts")) + " · TheBackup";
  $("view").replaceChildren();
  if (tab === "storage") {
    storageView().then(giveFocus).catch(report);
    return;
  }
  if (!active && tab === "plans") return sharedPlanList();
  if (!active) {
    $("view").append(
      div(
        "panel empty setup",
        icon("accounts"),
        el("h1", "", t("no_account_has_backups_yet")),
        el("p", "", t("every_account_starts_without_backups")),
        div(
          "actions",
          chooseButton("primary"),
          btn(t("bring_accounts_back"), () => addLocation({ find: true }), "", "history"),
          btn(
            t("new_shared_job"),
            () => {
              tab = "plans";
              render();
              return newSharedJob();
            },
            "",
            "plans",
          ),
        ),
      ),
      el("h2", "subhead", t("server_settings")),
      div("setup-settings", resellerButton(), noticesButton(), restoreConditionsButton(), hookButton()),
    );
    return;
  }
  if (tab === "vault") {
    vaultView().then(giveFocus).catch(report);
    return;
  }
  if (tab === "queue") {
    queueView().catch(report);
    return;
  }
  if (active.Damaged && tab !== "accounts") return empty(t("damaged_account"), t("damaged_what_to_do"));
  if (active.Held && tab !== "accounts") {
    recoveryReview(state.Recovery);
    return;
  }
  if (isAdmin() && active.Changed && tab === "history") {
    accountHistories().catch(report);
    return;
  }
  if (isAdmin() && state.ExpiryHold && tab !== "accounts") $("view").append(expiryNotice());
  ({
    history: isCustomer() ? customerPage : points,
    activity: jobs,
    accounts: overview,
    plans: planList,
    policy: settings,
  })[tab]();
  drawn = $("view").firstChild;
  if (
    (working() && tab !== "policy" && tab !== "plans") ||
    (tab === "accounts" && (accounts.some((a) => a.Active) || departed?.Accounts.some((d) => d.Removing)))
  ) {
    renderLater();
  }
}
const typing = () => !!$("view").querySelector(":is(input:not([type=checkbox]), select, textarea):focus");
// Nothing is pulled away from somebody who types, chooses, marks a text or has
// a window open. A page that nobody sees can wait as well, except the one of a
// customer, which takes the next step on its own.
const occupied = () =>
  typing() ||
  $("dialog").open ||
  !!document.querySelector(".menu:popover-open") ||
  !getSelection().isCollapsed ||
  (document.hidden && !isCustomer());
function renderLater() {
  clearTimeout(timer);
  timer = setTimeout(() => {
    if (occupied()) return renderLater();
    askAgain();
  }, 4000);
}
const askAgain = () =>
  refresh().catch((error) => {
    report(error);
    if (error.offline) renderLater();
  });
// While a job runs, only its account has news. The list of all accounts can be
// long, so it follows at the end.
async function refresh() {
  if (tab === "accounts" || !working()) return load();
  const seq = revision,
    from = tab;
  const detail = await api("status");
  if (seq !== revision || tab !== from) return;
  if (occupied()) return renderLater();
  takeState(detail);
  return working() ? render() : load();
}
function head(title, subtitle, ...actions) {
  $("view").append(
    div("head", div("", el("h1", "", title), el("p", "", subtitle)), div("actions", ...actions)),
  );
}
function empty(title, text) {
  $("view").append(div("empty panel", icon("history"), el("h2", "", title), el("p", "", text)));
}
function metric(label, value, symbol) {
  return div("", div("meta", icon(symbol), label), div("metric", value));
}
function restorePicture(p) {
  return linkPicture(
    { symbol: "box", title: t("backup"), note: when(p.Time) },
    { symbol: "server", title: active.Name, note: t("live_account") },
    "arrow",
  );
}
// Choose where the files go. The picture says what each choice touches.
function restoreFiles(data, point, original, separate) {
  const picture = restorePicture(point);
  const name =
    data.Path === "homedir" ? t("the_home_folder") : plainName(data.Path.replace(/^homedir\//, ""));
  const ways = [
    ...(separate
      ? [
          {
            title: t("a_new_folder"),
            note: t("existing_files_stay_as_they_are"),
            symbol: "folder",
            to: {
              symbol: "folder",
              title: t("new_folder"),
              note: t("in_the_home_folder_of", { name: active.Name }),
            },
            label: t("restore_a_copy"),
            run: () => submit("copy", data),
          },
        ]
      : []),
    ...(original
      ? [
          {
            title: t("their_original_place"),
            note:
              t("you_see_the_differences_first_nothing") +
              (data.Path === "homedir" ? " " + t("mail_is_restored_separately") : ""),
            symbol: "server",
            to: { symbol: "server", title: active.Name, note: t("live_files_after_your_review") },
            label: t("compare_with_current_files"),
            run: () => submit("previewFiles", data),
          },
        ]
      : []),
  ];
  let chosen = ways[0];
  const start = btn(chosen.label, () => chosen.run(), "primary");
  const pick = (way) => {
    chosen = way;
    picture.to(way.to);
    start.textContent = way.label;
  };
  const options = ways.map((way, i) => {
    const input = el("input", "");
    input.type = "radio";
    input.name = "restoreWay";
    input.checked = i === 0;
    input.onchange = () => pick(way);
    return el(
      "label",
      "way",
      input,
      icon(way.symbol),
      div("", el("strong", "", way.title), el("small", "", way.note)),
    );
  });
  pick(chosen);
  modal(
    "folder",
    t("where_should_the_files_go"),
    el("p", "", t("restoring") + " · ", el("strong", "", name)),
    div("ways", ...options),
    div(
      "actions",
      start,
      btn(t("cancel"), () => $("dialog").close(), "link"),
    ),
  );
  $("body").prepend(picture.element);
}
function compare(list) {
  const earlier = el("select", ""),
    later = el("select", "");
  for (const p of list) {
    for (const input of [earlier, later])
      input.append(new Option(when(p.Time) + " · " + pointLabel(p) + " · " + p.ID.slice(0, 8), p.ID));
  }
  function pair() {
    const group = pointGroup(list[later.selectedIndex]);
    for (const [i, opt] of Array.from(earlier.options).entries())
      opt.disabled = pointGroup(list[i]) !== group || i === later.selectedIndex;
    earlier.selectedIndex = Array.from(earlier.options).findIndex((opt) => !opt.disabled);
  }
  pair();
  later.onchange = pair;
  const output = div("changes");
  const labels = {
    "+": t("added"),
    "-": t("removed"),
    M: t("changed"),
    U: t("metadata"),
    T: t("type_changed"),
    "?": t("check_integrity"),
  };
  async function run() {
    if (earlier.value === later.value) {
      output.textContent = t("select_two_different_backups");
      return;
    }
    const [before, after] = [earlier, later]
      .sort((a, b) => b.selectedIndex - a.selectedIndex)
      .map((i) => list[i.selectedIndex]);
    output.textContent = t("comparing_recovery_points");
    const { Changes } = await api("compare", { Before: before.ID, ID: after.ID }).catch((error) => {
      output.replaceChildren();
      throw error;
    });
    const changes = Changes || [];
    output.replaceChildren(
      el(
        "p",
        "",
        t("changes", { count: changes.length }) +
          " · " +
          before.ID.slice(0, 8) +
          " → " +
          after.ID.slice(0, 8),
      ),
    );
    let cursor = 0;
    function more() {
      const end = Math.min(changes.length, cursor + 50);
      for (; cursor < end; cursor++) {
        const c = changes[cursor];
        const restore =
          canRecoverHome(before, "homedir" + c.Path.replace(/\/$/, "")) &&
          (c.Modifier === "-" || c.Modifier === "M");
        output.append(
          div(
            "row",
            div(
              "grow",
              el("strong", "", plainName(c.Path)),
              el("small", "", labels[c.Modifier] || c.Modifier),
            ),
            restore
              ? btn(t("recover_earlier"), () =>
                  confirmTask("copy", { ID: before.ID, Path: "homedir" + c.Path.replace(/\/$/, "") }, before),
                )
              : "",
          ),
        );
      }
      if (cursor < changes.length) {
        const b = btn(
          t("show_more"),
          () => {
            b.remove();
            more();
          },
          "link",
        );
        output.append(b);
      }
    }
    more();
  }
  modal(
    "history",
    t("compare_backups"),
    el("p", "", t("see_which_files_changed_between_two")),
    el("label", "mail-field", t("first_backup"), earlier),
    el("label", "mail-field", t("second_backup"), later),
    btn(t("compare"), run, "primary"),
    output,
  );
}
const openable = (a) => !a.Held && !a.Missing && !a.Changed && !a.Damaged;
const findable = (a) => (a.Name + " " + (a.Domain || "")).toLowerCase();
// A long list of accounts appears in parts.
const listStep = 100;
let filterName = "",
  filterState = "all",
  shownAccounts = listStep;
const selected = new Set();
function overview() {
  head(
    t("accounts"),
    t("accounts_with_backups", {
      count: accounts.filter((a) => !a.Off && !a.Missing).length,
      all: accounts.filter((a) => !a.Missing).length + others,
    }),
    ...moreMenu(
      btn(t("refresh"), () => load()),
      ...(isAdmin()
        ? [
            btn(t("bring_accounts_back"), () => addLocation({ find: true })),
            ...(accounts.some(reassignable) ? [btn(t("reassign_histories"), () => reassignHistories())] : []),
            resellerButton(),
            noticesButton(),
            restoreConditionsButton(),
          ]
        : []),
    ),
    ...(isAdmin() ? [chooseButton("primary")] : []),
  );
  const rows = div("panel");
  const query = el("input", "");
  query.type = "search";
  query.value = filterName;
  query.placeholder = t("find_an_account");
  query.setAttribute("aria-label", t("find_an_account"));
  const filter = el("select", "");
  filter.setAttribute("aria-label", t("filter_by_status"));
  for (const [key, text] of Object.entries({
    all: t("all_accounts"),
    ...(isAdmin()
      ? {
          disconnected: t("disconnected_histories"),
          changed: t("reused_usernames"),
          previous: t("multiple_histories"),
          missing: t("missing_accounts"),
          held: t("recovery_on_hold"),
          expiry: t("expiry_suspended"),
        }
      : {}),
    empty: t("no_backup"),
    partial: t("partial_backups_only"),
    stale: t("full_backup_over_24_hours_old"),
    busy: t("in_progress"),
    failed: t("last_operation_failed_or_incomplete"),
  })) {
    filter.append(new Option(text, key, false, key === filterState));
  }
  const chosen = () => accounts.filter((a) => openable(a) && selected.has(a.Name)).map((a) => a.Name);
  const action = btn(t("manage_selected"), () => batch(chosen()), "primary");
  const clear = btn(
    t("clear"),
    () => {
      selected.clear();
      draw();
    },
    "link",
  );
  const pick = btn(t("select_all"), () => {
    const targets = visible().filter((a) => !a.Active && openable(a));
    if (targets.length > 200) {
      notice(t("narrow_the_list_to_200_accounts"), true);
      return;
    }
    selected.clear();
    targets.forEach((a) => selected.add(a.Name));
    draw();
  });
  function update() {
    const n = chosen().length;
    action.textContent = t("manage_selected_2", { n });
    action.hidden = clear.hidden = n === 0;
    action.disabled = n > 200;
  }
  function visible() {
    return accounts.filter(
      (a) =>
        findable(a).includes(filterName.toLowerCase().trim()) &&
        {
          all: true,
          disconnected: a.Missing || a.Changed || a.HistoryCount,
          changed: a.Changed,
          previous: a.HistoryCount > 0,
          missing: a.Missing,
          held: a.Held,
          expiry: a.ExpiryHold,
          empty: !a.Latest && !a.Held && !a.Damaged,
          partial: a.Latest && !a.Full,
          stale: a.Full && Date.now() - Date.parse(a.Full.Time) > 86400000,
          busy: a.Active,
          failed: a.Failed,
        }[filterState],
    );
  }
  function draw() {
    const list = visible();
    rows.replaceChildren();
    if (!list.length) rows.append(div("empty", t("no_matching_accounts")));
    for (const a of list.slice(0, shownAccounts)) {
      const check = el("input", "");
      check.type = "checkbox";
      check.disabled = !openable(a);
      check.checked = openable(a) && selected.has(a.Name);
      check.setAttribute("aria-label", t("select", { name: a.Name }));
      check.onchange = () => {
        if (check.checked) selected.add(a.Name);
        else selected.delete(a.Name);
        update();
      };
      rows.append(
        div(
          "row account-row",
          ...(isAdmin() ? [check] : []),
          div(
            "grow",
            el("strong", "", a.Name),
            el("small", "", ...addressParts(accountFacts(a))),
            ...(deletedItem(a)?.Issue ? [el("small", "bad", said(deletedItem(a).Issue))] : []),
          ),
          healthLine(a),
          div("actions", ...accountActions(a)),
        ),
      );
    }
    if (list.length > shownAccounts)
      rows.append(
        div(
          "row",
          btn(
            t("show_more_accounts_left", { count: list.length - shownAccounts }),
            () => {
              shownAccounts += listStep;
              draw();
              rows.children[shownAccounts - listStep].querySelector("button")?.focus({ preventScroll: true });
            },
            "link",
          ),
        ),
      );
    if (others && isAdmin() && filterState === "all" && !filterName)
      rows.append(
        div(
          "row",
          div(
            "grow",
            el("strong", "", t("accounts_without_backups", { count: others })),
            el("small", "", t("they_stay_off_until_you_choose")),
          ),
          chooseButton("link"),
        ),
      );
    if (departed && filterState === "all" && !filterName) rows.append(deletedRuleRow());
    update();
  }
  query.oninput = filter.onchange = () => {
    filterName = query.value;
    filterState = filter.value;
    shownAccounts = listStep;
    draw();
  };
  draw();
  $("view").append(div("actions filters", query, filter, ...(isAdmin() ? [pick, clear, action] : [])), rows);
}
function accountFacts(a) {
  if (a.Damaged) return t("damaged_what_to_do");
  return [
    a.Domain,
    a.Directory && t("server_folder"),
    a.Held ? t("review_required") : t("backups_2", { count: a.Count }),
    a.Copies?.length
      ? t("and_copies", { place: storageKind(a.Destination), count: a.Copies.length })
      : storageKind(a.Destination),
    a.ExpiryHold && t("expiry_suspended"),
    a.HistoryCount && t("histories", { count: a.HistoryCount + 1 }),
  ]
    .filter(Boolean)
    .join(" · ");
}
function accountActions(a) {
  if (a.Missing && !a.Held && deletedItem(a)) return deletedActions(a);
  const histories = async () => {
    await load(a.Name, "history");
    if (active?.Name === a.Name) return accountHistories();
  };
  return [
    ...((a.HistoryCount || a.Missing) && (!a.Changed || a.Held)
      ? [btn(t("histories_2"), histories, "", "history")]
      : []),
    btn(
      openable(a) ? t("open") : t("review"),
      () => load(a.Name, "history"),
      "",
      "arrow",
    ),
  ];
}
function healthLine(a) {
  const [mood, text] = accountHealth(a);
  const line = div("health " + mood, el("i", "dot " + mood), el("strong", "", text));
  line.title = a.Full || a.Latest ? t("last_backup", { date: when((a.Full || a.Latest).Time) }) : "";
  return line;
}
function batch(targets) {
  async function start(action) {
    const res = await api(action, { Targets: targets });
    selected.clear();
    await load(active.Name, "accounts");
    const failures = res.Batch.filter((item) => !item.Queued);
    const queued = res.Batch.length - failures.length;
    modal(
      "check",
      t("batch_results"),
      el("p", "", t("of_queued_check_activity_on_each", { queued, count: targets.length })),
      ...failures.map((item) => el("p", "", item.Account + " · " + said(item.Reason))),
      btn(t("done"), () => $("dialog").close()),
    );
  }
  modal(
    "accounts",
    t("manage_accounts", { count: targets.length }),
    el("p", "modal-note", targets.join(", ")),
    el("p", "", t("the_servers_queue_limits_apply_busy")),
    div(
      "actions",
      btn(t("cancel"), () => $("dialog").close()),
      btn(t("check_backups"), () => start("batchCheck")),
      btn(t("start_backups"), () => start("batchBackup"), "primary"),
    ),
  );
}
function confirmUndo(job) {
  modal(
    "history",
    t("undo_file_restore_2"),
    el("p", "modal-note", active.Name + " · " + when(job.Finished)),
    el("code", "", plainName(job.Path)),
    el("p", "", t("the_previous_files_will_return_to")),
    div(
      "actions",
      btn(t("cancel"), () => $("dialog").close()),
      btn(t("undo_restore"), () => submit("undoFiles", { ID: job.ID }), "primary"),
    ),
  );
}
async function fileReview(job) {
  const seq = ++browseID;
  modal("folder", t("review_changes"), el("p", "", t("loading_preview")));
  const { Review } = await api("fileReview", { ID: job.ID });
  if (seq !== browseID || !$("dialog").open) return;
  const totals = Review.Totals;
  const items = Review.Items || [];
  const replace = el("input", "");
  replace.type = "checkbox";
  const choice = el("label", "restore-option", replace, t("replace_existing_files_that_differ"));
  choice.hidden = !totals.Replace;
  const apply = btn(
    t("restore_missing_files"),
    () => submit("applyFiles", { ID: job.ID, Overwrite: replace.checked }),
    "primary",
  );
  const summary = el("p", "");
  summary.setAttribute("role", "status");
  const details = div("restore-list");
  const search = el("input", "");
  search.type = "search";
  search.placeholder = t("filter_by_file_or_folder");
  search.setAttribute("aria-label", search.placeholder);
  const filters = el("select", "");
  filters.setAttribute("aria-label", t("filter_changes"));
  const actions = {
    replace: t("different"),
    create: t("missing"),
    mkdir: t("new_folder"),
    same: t("unchanged"),
    skip: t("skipped"),
  };
  filters.append(new Option(t("all_changes"), ""));
  for (const [key, name] of Object.entries(actions))
    if (items.some((i) => i.Action === key)) filters.append(new Option(name, key));
  function draw() {
    const shown = items.filter(
      (i) =>
        (!filters.value || i.Action === filters.value) &&
        i.Path.toLowerCase().includes(search.value.toLowerCase()),
    );
    details.replaceChildren();
    let index = 0;
    function more() {
      const end = Math.min(shown.length, index + 80);
      for (; index < end; index++) {
        const item = shown[index];
        const label =
          item.Action === "replace"
            ? replace.checked
              ? t("replace")
              : t("keep_current")
            : actions[item.Action];
        details.append(
          div(
            "row",
            div("grow", el("code", "", plainName(item.Path))),
            el("small", item.Action === "replace" && replace.checked ? "bad" : "muted", label),
          ),
        );
      }
      if (index < shown.length) {
        const b = btn(
          t("show_more"),
          () => {
            b.remove();
            more();
          },
          "link",
        );
        details.append(b);
      }
    }
    more();
    if (!shown.length)
      details.append(el("p", "", items.length ? t("no_matching_paths") : t("this_folder_is_empty")));
  }
  function update() {
    const adding = totals.Create + totals.Folders;
    apply.disabled = adding === 0 && !replace.checked;
    apply.textContent = replace.checked ? t("restore_and_replace") : t("restore_missing_files");
    summary.textContent =
      t("to_add", { adding }) +
      " · " +
      t("to_replace", { replace: replace.checked ? totals.Replace : 0 }) +
      " · " +
      t("to_keep", { count: totals.Same + (replace.checked ? 0 : totals.Replace) }) +
      " · " +
      t("skipped_2", { skipped: totals.Skipped });
    draw();
  }
  replace.onchange = update;
  search.oninput = draw;
  filters.onchange = draw;
  update();
  const point = state.Points?.find((p) => p.ID === job.Point);
  modal(
    "folder",
    t("review_changes"),
    el("p", "modal-note", active.Name + " · " + when(point?.Time)),
    el("code", "", plainName(job.Path)),
    summary,
    div("actions restore-filter", search, filters),
    details,
    choice,
    el("p", "muted", t("files_outside_this_backup_stay_in")),
    div(
      "actions",
      btn(t("cancel"), () => $("dialog").close()),
      apply,
    ),
  );
}
function databaseResult(job) {
  const result = div("database-result");
  result.append(el("code", "", job.Result));
  if (job.State === "Completed" && job.PrepareSwap) {
    result.append(
      el(
        "small",
        "",
        job.CanSwap
          ? switchesLive(job)
            ? t("verified_copy_review_it_first")
            : t("verified_copy_pause_writes_and_close")
          : t("prepared_copy_check_activity_for_later"),
      ),
    );
  } else if (job.State === "Completed") {
    result.append(
      el(
        "small",
        "ok",
        job.Path.startsWith("mysql/")
          ? t("tables_restored_review_the_copy_in", { tables: job.Tables })
          : t("tables_restored_review_the_copy_in_2", { tables: job.Tables }),
      ),
    );
  } else if (job.State !== "Running") {
    result.append(el("small", "bad", t("the_copy_may_be_incomplete_inspect")));
  }
  if (job.CleanupUser && job.State !== "Running")
    result.append(
      el("small", "bad", t("check_the_temporary_database_login_in", { cleanupUser: job.CleanupUser })),
    );
  return result;
}
function annotate(p) {
  const mark = state.Notes?.[p.ID] || {};
  const note = el("input", "");
  note.value = mark.Note || "";
  note.maxLength = 100;
  const pin = el("input", "");
  pin.type = "checkbox";
  pin.checked = !!mark.Pinned;
  const period = el("select", "");
  if (mark.Until) period.append(new Option(t("keep_until", { date: when(mark.Until) }), "keep"));
  period.append(
    new Option(t("until_i_remove_protection"), "permanent"),
    new Option(t("for_a_number_of_days"), "days"),
  );
  const days = queueNumber(30, 1, 36500);
  const duration = el("label", "", t("days_from_today"), days);
  const help = el("p", "muted", "");
  const details = div(
    "queue-fields protection-period",
    el("label", "", t("protection_period"), period),
    duration,
    help,
  );
  function showProtection() {
    duration.hidden = !pin.checked || period.value !== "days";
    details.hidden = !pin.checked && !mark.Pinned;
    period.parentElement.hidden = !pin.checked;
    help.textContent = !pin.checked
      ? t("the_next_retention_check_can_expire")
      : period.value === "permanent"
        ? t("this_point_stays_protected_until_you")
        : t("when_protection_ends_the_jobs_retention");
  }
  pin.onchange = period.onchange = showProtection;
  showProtection();
  modal(
    "lock",
    t("recovery_point_details"),
    el("p", "modal-note", active.Name + " · " + when(p.Time)),
    el("code", "", p.ID),
    el("p", "", pointLabel(p)),
    ...(p.Partial ? [el("p", "", t("this_recovery_point_cannot_recreate_a"))] : []),
    el("p", "", t("added_to_storage", { bytes: bytes(p.Added) })),
    btn(
      active.Directory ? t("browse_directory") : t("browse_account_package"),
      () => browse(p, ""),
      "link",
      "folder",
    ),
    el("label", "mail-field", t("administrator_note"), note),
    el("label", "restore-option", pin, t("protect_this_recovery_point_from_automatic")),
    details,
    div(
      "actions",
      btn(t("cancel"), () => $("dialog").close()),
      btn(
        t("save"),
        async () => {
          if (!duration.hidden && !days.reportValidity()) return;
          const seq = browseID,
            Annotation = { Note: note.value, Pinned: pin.checked };
          if (pin.checked && period.value === "keep") Annotation.Until = mark.Until;
          await api("annotate", {
            ID: p.ID,
            Annotation,
            PreviousMark: mark,
            PinDays: duration.hidden ? 0 : days.valueAsNumber,
          });
          closeWindow(seq);
          await load();
          notice(t("recovery_point_updated"));
        },
        "primary",
      ),
    ),
  );
}
function settings() {
  head(
    t("settings"),
    t("how_is_backed_up", { name: active.Name }),
    ...moreMenu(
      ...(active.Pilot
        ? []
        : [
            ...(!active.Directory ? [btn(t("reseller_access"), () => resellerSettings(active.Name))] : []),
            activityButton(),
            hookButton(),
            restoreConditionsButton(),
          ]),
    ),
  );
  if (active.Off)
    $("view").append(
      div(
        "panel off-note",
        div("", el("strong", "", t("backups_are_off")), el("p", "muted", t("these_settings_wait"))),
        btn(t("switch_backups_on"), () => chooseAccounts(active.Name), "primary"),
      ),
    );
  else if (active.Suspended)
    $("view").append(
      div(
        "panel off-note",
        div(
          "",
          el("strong", "", t("suspended_backups_paused")),
          el("p", "muted", t("suspended_what_happens")),
        ),
      ),
    );
  // The page keeps asking for news while the form is open.
  const Version = state.SettingsVersion;
  const schedule = calendarEditor(state.Schedule, state.Calendar);
  const format = formatEditor(state.Format);
  const retention = retentionEditor(state.Retention, state.LockDays);
  const monitor = monitorEditor(state.Monitor);
  const email = el("input", "");
  email.type = "email";
  email.value = state.AlertEmail;
  email.autocomplete = "off";
  email.maxLength = 254;
  const allowed = el("input", "");
  allowed.type = "checkbox";
  allowed.checked = state.OnDemand;
  const mailboxRecovery = el("input", "");
  mailboxRecovery.type = "checkbox";
  mailboxRecovery.checked = state.MailboxRecovery;
  const restrictions = el("input", "");
  restrictions.type = "checkbox";
  restrictions.checked = state.MailboxRestrictions;
  mailboxRecovery.onchange = () => {
    restrictions.disabled = !mailboxRecovery.checked;
    if (restrictions.disabled) restrictions.checked = false;
  };
  mailboxRecovery.onchange();
  const mailRecovery = el("input", "");
  mailRecovery.type = "checkbox";
  mailRecovery.checked = state.MailRecovery;
  const mailRuleGrants = rulePermissions();
  const forwardRecovery = el("input", "");
  forwardRecovery.type = "checkbox";
  forwardRecovery.checked = state.ForwardRecovery;
  const domainForwardRecovery = el("input", "");
  domainForwardRecovery.type = "checkbox";
  domainForwardRecovery.checked = state.DomainForwardRecovery;
  const databaseRecovery = el("input", "");
  databaseRecovery.type = "checkbox";
  databaseRecovery.checked = state.DatabaseRecovery;
  const postgresRecovery = el("input", "");
  postgresRecovery.type = "checkbox";
  postgresRecovery.checked = state.PostgresRecovery;
  const mysqlReplace = replacementPermission(databaseRecovery, state.MySQLReplace);
  const postgresReplace = replacementPermission(postgresRecovery, state.PostgresReplace);
  const mysqlUsers = el("input", ""),
    pgUsers = el("input", "");
  mysqlUsers.type = pgUsers.type = "checkbox";
  mysqlUsers.checked = state.MySQLUsers;
  pgUsers.checked = state.PostgresUsers;
  const dnsRecovery = el("input", "");
  dnsRecovery.type = "checkbox";
  dnsRecovery.checked = state.DNSRecovery;
  const cronRecovery = el("input", "");
  cronRecovery.type = "checkbox";
  cronRecovery.checked = state.CronRecovery;
  const sslRecovery = el("input", "");
  sslRecovery.type = "checkbox";
  sslRecovery.checked = state.SSLRecovery;
  const ftpRecovery = el("input", "");
  ftpRecovery.type = "checkbox";
  ftpRecovery.checked = state.FTPRecovery;
  const originals = el("input", "");
  originals.type = "checkbox";
  originals.checked = state.OriginalRestore;
  async function save() {
    const trigger = schedule.read();
    const Retention = retention.read();
    const Monitor = monitor.read();
    if (!trigger || !Retention || !Monitor) return;
    const { At, Calendar } = trigger;
    if (!email.reportValidity()) return;
    const data = {
      Version,
      Monitor,
      Schedule: At,
      Format: format.box.value,
      LockDays: retention.lockDays(),
      OnDemand: allowed.checked,
      DatabaseRecovery: databaseRecovery.checked,
      PostgresRecovery: postgresRecovery.checked,
      MySQLReplace: mysqlReplace.checked,
      PostgresReplace: postgresReplace.checked,
      MySQLUsers: mysqlUsers.checked,
      PostgresUsers: pgUsers.checked,
      DNSRecovery: dnsRecovery.checked,
      CronRecovery: cronRecovery.checked,
      SSLRecovery: sslRecovery.checked,
      FTPRecovery: ftpRecovery.checked,
      MailboxRecovery: mailboxRecovery.checked,
      MailboxRestrictions: restrictions.checked,
      MailRecovery: mailRecovery.checked,
      ForwardRecovery: forwardRecovery.checked,
      DomainForwardRecovery: domainForwardRecovery.checked,
      MailRules: mailRuleGrants.read(),
      OriginalRestore: originals.checked,
      Retention,
      Calendar,
      AlertEmail: email.value.trim(),
    };
    async function commit() {
      await api("policy", data);
      $("dialog").close();
      await load();
      notice(t("settings_saved"));
    }
    const same = Object.entries(Retention).every(([key, n]) => (state.Retention?.[key] || 0) === n);
    return same ? commit() : saveWithRetention(Retention, active.Name, commit);
  }
  const levels = customerLevels({
    restore: [originals, mailRecovery, databaseRecovery, mysqlReplace, postgresRecovery, postgresReplace],
    extra: [allowed, dnsRecovery, cronRecovery, sslRecovery, ftpRecovery],
    rest: [
      mailboxRecovery,
      restrictions,
      forwardRecovery,
      domainForwardRecovery,
      mysqlUsers,
      pgUsers,
      ...mailRuleGrants.items.flatMap((item) => [...item.querySelectorAll("input")]),
    ],
  });
  const card = (title, ...items) => el("section", "panel settings card", el("h2", "", title), ...items);
  const more = (title, note, ...items) =>
    el("details", "settings", el("summary", "", el("strong", "", title), el("small", "", note)), ...items);
  const next = state.Protection?.Next;
  const nextRun = el("p", "next-run", icon("history"), next ? t("next_backup", { time: soon(next) }) : "");
  const form = div(
    "settings-form",
    el("section", "panel settings card", schedule.element, nextRun),
    card(t("how_far_back_do_you_want"), ...retention.choices()),
    card(t("where_are_the_backups"), ...savedTo(active.Name)),
    card(
      t("who_hears_about_problems"),
      el(
        "label",
        "email-line",
        t("email_me_if_a_backup_fails"),
        email,
        el("small", "muted", t("at_most_one_email_an_hour")),
      ),
    ),
    ...(active.Directory || active.Pilot ? [] : [card(t("what_the_customer_can_do"), ...levels.items)]),
    el("h2", "subhead", t("more_settings")),
    div(
      "panel more-settings",
      ...(active.Directory || active.Pilot
        ? []
        : [
            more(
              t("each_permission_separately"),
              t("restore_and_download_permissions_in_cpanel"),
              el("p", "", t("these_apply_to_the_account_and")),
              el("label", "", allowed, t("allow_on_demand_backups_once_per")),
              el("label", "", originals, t("allow_this_account_to_restore_files")),
              el("p", "", t("this_allows_the_account_and_its")),
              el("label", "", mailboxRecovery, t("allow_the_account_to_restore_mailbox")),
              el("p", "", t("the_account_and_its_applications_can")),
              el("label", "", restrictions, t("allow_the_account_to_reapply_saved")),
              el("p", "", t("requires_mailbox_settings_access_the_account")),
              el("label", "", mailRecovery, t("allow_the_account_to_recover_email")),
              el("p", "", t("account_users_and_their_applications_can")),
              el("label", "", forwardRecovery, t("allow_the_account_to_restore_address")),
              el("label", "", domainForwardRecovery, t("allow_the_account_to_restore_domain")),
              el("p", "", t("each_grant_lets_the_account_and")),
              ...mailRuleGrants.items,
              el("p", "", t("these_permissions_let_the_account_and")),
              el("label", "", databaseRecovery, t("allow_the_account_to_download_and")),
              el("label", "", postgresRecovery, t("allow_the_account_to_download_and_2")),
              el("p", "", t("applications_running_as_the_account_can")),
              el("label", "", mysqlReplace, t("allow_mysql_and_mariadb_replacement_and")),
              el("label", "", postgresReplace, t("allow_postgresql_replacement_and_undo")),
              el("p", "", t("requires_the_matching_backup_permission_the")),
              el("label", "", mysqlUsers, t("allow_mysql_and_mariadb_user_recovery")),
              el("label", "", pgUsers, t("allow_postgresql_user_recovery")),
              el("p", "", t("this_lets_the_account_and_its")),
              el("label", "", dnsRecovery, t("allow_the_account_to_restore_dns")),
              el("p", "", t("the_account_and_its_applications_can_2")),
              el("label", "", cronRecovery, t("allow_the_account_to_restore_cron")),
              el("p", "", t("anyone_running_as_this_account_can")),
              el("label", "", sslRecovery, t("allow_the_account_to_restore_ssl")),
              el("p", "", t("this_account_and_its_applications_can")),
              el("label", "", ftpRecovery, t("allow_the_account_to_restore_ftp")),
              el("p", "", t("this_account_and_its_applications_can_2")),
            ),
          ]),
      more(t("backup_format"), t("incremental_suits_most_accounts"), format.element),
      more(t("warnings"), t("get_told_when_a_backup_is"), monitor.element),
      more(t("s3_object_lock"), t("stop_anyone_from_deleting_backups_early"), retention.lock),
    ),
  );
  const values = () => fieldValues(form);
  const before = values();
  const bar = div(
    "settings-save",
    el("span", "", t("you_have_unsaved_changes")),
    btn(t("undo"), render, "link"),
    btn(t("save"), save, "primary"),
  );
  const check = () => {
    bar.hidden = values() === before;
    nextRun.hidden = !next || !bar.hidden;
  };
  form.oninput = form.onchange = (event) => {
    if (event.target.name !== "customerLevel") levels.sync();
    check();
  };
  check();
  $("view").append(
    form,
    bar,
    el("h2", "subhead", t("maintenance")),
    div(
      "panel more-settings",
      more(
        t("check_and_repair"),
        state.Checked && !state.Checked.startsWith("0001")
          ? t("last_full_check", { time: ago(state.Checked) })
          : t("last_full_check_never"),
        div(
          "tasks",
          ...[
            [t("refresh_the_list"), t("read_the_stored_backups_again"), () => submit("index", {})],
            [t("check_all_data"), t("read_every_block_and_verify_it"), () => confirmTask("check")],
            [t("free_up_space"), t("remove_data_no_backup_needs"), () => confirmTask("compact")],
            ...(active.Copies?.length
              ? [[t("update_the_copies"), t("copy_anything_that_is_missing"), () => confirmTask("sync")]]
              : []),
          ].map(([title, note, run]) => place({ title, note, symbol: "check" }, run)),
        ),
      ),
      more(t("queue"), t("priority_and_retries_when_several_jobs"), queuePolicy()),
    ),
  );
}
// Every window shares one frame: a symbol and the question on top, the content,
// and the buttons in a bar at the bottom. The symbol also sets the tone.
const windowTones = { bin: "fail", problem: "fail", check: "good" };
// The account that the open window is about.
let windowAccount;
// A slow answer closes only the window that asked for it.
const closeWindow = (seq) => seq === browseID && $("dialog").close();
function modal(symbol, title, ...items) {
  windowAccount = active?.Name;
  const h = el("h2", "", title);
  h.id = "modalTitle";
  const note = items[0]?.classList?.contains("modal-note") ? [items.shift()] : [];
  const main = div("modal-main", ...items);
  // The last button row becomes the bar, also when a form holds it.
  let bar = main.lastElementChild;
  while (bar?.tagName === "DIV" && !bar.matches(".actions, .row, .panel")) bar = bar.lastElementChild;
  let foot = bar?.matches("div.actions:not(.filters):has(button)") ? bar : null;
  if (foot) {
    foot.className = "modal-foot";
    const primary = foot.querySelector(".primary");
    if (primary) foot.append(primary);
    foot.remove();
  }
  if (main.children.length === 1 && main.textContent.endsWith("…")) {
    main.append(...["", "w82", "w64"].map((width) => div("skeleton " + width)));
    main.setAttribute("aria-busy", "true");
  } else if (!foot) {
    // A single button at the end moves to the bar. Otherwise offer a way out.
    const last = main.lastElementChild;
    foot = div(
      "modal-foot",
      last?.matches("button:not(.place)") ? last : btn(t("close"), () => $("dialog").close()),
    );
  }
  const tone = windowTones[symbol] || "";
  const short = !main.querySelector(
    "table, pre, textarea, .panel, .row, .places, .ways, .retention, [class*=list], [class*=compare], [class*=grid], [class*=rows]",
  );
  $("body").replaceChildren(
    div("modal-head", el("span", "badge " + tone, icon(symbol)), div("", h, ...note)),
    ...(main.childNodes.length ? [main] : []),
    ...(foot ? [foot] : []),
  );
  $("dialog").className = [tone === "fail" && "danger", short && "short"].filter(Boolean).join(" ");
  if (!$("dialog").open) $("dialog").showModal();
  h.tabIndex = -1;
  h.focus();
}
$("dialog").onclose = () => {
  browseID++;
  if (
    !$("dialog").open &&
    $("body").querySelector(
      ".history-private,.cron-private,.forward-private,.routing-private,.mailbox-private,.conditions-private,.hooks-private,.monitor-private,.grant-private,.notices-private,.activity-private,.db-user-private,.db-switch-private,.clone-private,.factor-private,.filter-private,.lock-private",
    )
  )
    $("body").replaceChildren();
};
function confirmTask(action, data = {}, point) {
  if (action === "copy") {
    const original =
      !active.Directory &&
      (isAdmin() || state.OriginalRestore) &&
      pointPart(point, "home") &&
      !managedMailPath(data.Path);
    restoreFiles(data, point, original, !original || resellerCan("copy"));
    return;
  }
  const details = {
    backup: [
      t("back_up", { name: active.Name }),
      (active.Directory
        ? t("this_saves_the_configured_server_directory")
        : t("this_queues_a_full_account_capture")) +
        (isAdmin() ? " " + t("format", { format: backupFormat(state.Format) }) : ""),
      t("start_backup"),
    ],
    sync: [
      t("sync_secondary_repositories"),
      t("copy_available_recovery_points_to_this", { copies: active.Copies?.join(", ") }),
      t("sync_copies"),
    ],
    compact: [
      t("reclaim_unused_storage"),
      t("this_permanently_removes_data_no_longer"),
      t("reclaim_storage"),
    ],
    check: [t("check_all_stored_data"), t("this_reads_the_entire_repository_and"), t("start_check")],
    cancel: [t("cancel_this_job"), t("an_interrupted_restore_can_leave_a"), t("cancel_job")],
    restoreDatabase: [
      t("restore_a_database_copy"),
      t("thebackup_creates_a_new_database_for", { name: active.Name }),
      t("create_database_copy"),
    ],
    downloadDatabase: [
      t("prepare_database_download"),
      t("database_dumps_can_contain_private_information"),
      t("prepare_download"),
    ],
    download: [t("prepare_download_2"), t("the_download_will_be_available_in"), t("prepare_download")],
  }[action];
  const symbol = {
    compact: "bin",
    check: "shield",
    cancel: "problem",
    restoreDatabase: "database",
    downloadDatabase: "down",
    download: "down",
  }[action];
  const context = point && " · " + when(point.Time) + " · " + point.ID.slice(0, 8);
  const children = [
    el("p", "modal-note", active.Name + (context || "")),
    el("p", "", details[1]),
    ...(point ? [el("code", "", plainName(data.Path || ""))] : []),
  ];
  children.push(
    div(
      "actions",
      btn(t("go_back"), () => $("dialog").close()),
      btn(details[2], () => submit(action, data), "primary"),
    ),
  );
  modal(symbol || "copy", details[0], ...children);
}
async function submit(action, data) {
  const account = active.Name,
    seq = browseID;
  // The list can change behind an open window and select another account.
  if ($("dialog").open && windowAccount !== account) return $("dialog").close();
  let reply;
  try {
    reply = await api(action, { ...data, Enqueue: true }, account);
  } catch (error) {
    if (!error.review || data.Acceptance) throw error;
    if (seq !== browseID || (!$("dialog").open && !isCustomer()) || active?.Name !== account) return;
    confirmConditions(account, action, data, error.review);
    return;
  }
  if (active?.Name !== account) return;
  closeWindow(seq);
  notice();
  if (isCustomer()) return follow(reply, action);
  await load(active.Name, action === "restoreMissing" ? "history" : "activity");
}
const messageCount = (n) => t("messages", { n });
function mailResult(job) {
  if (job.Action === "prepareMail") {
    if (job.State !== "Completed") return el("small", "", "");
    return el(
      "small",
      "",
      messageCount(job.Messages || 0) + (job.CanRestoreMail ? " · " + t("ready_for_30_minutes") : ""),
    );
  }
  const path = job.Target + (job.Result ? " · " + job.Result : "");
  if (job.State === "Conflict")
    return el("small", "bad", path + " · " + t("the_recovery_folder_has_changed_check"));
  if (job.State !== "Completed")
    return el(
      "small",
      "",
      path +
        (["Failed", "Cancelled", "Interrupted"].includes(job.State)
          ? " · " + t("check_the_mailbox_for_partial_results")
          : ""),
    );
  const summary = job.Reused
    ? job.Merge
      ? t("no_missing_messages")
      : t("verified_the_existing_copy")
    : t("recovered", { messages: messageCount(job.Messages || 0) });
  return el("small", "ok", summary + " · " + path);
}
async function mailboxes(point) {
  const seq = ++browseID;
  modal("mail", t("email_recovery"), el("p", "", t("reading_mailbox_names")));
  const { Mailboxes = [] } = await api("mailboxes", { ID: point.ID });
  if (seq !== browseID || !$("dialog").open) return;
  if (!Mailboxes.length) {
    modal("mail", t("email_recovery"), el("p", "", t("no_individual_mailboxes_were_found_in")));
    return;
  }
  const select = el("select", "");
  for (const address of Mailboxes) select.append(new Option(address, address));
  const prepare = btn(
    t("prepare_mailbox"),
    () => {
      const [user, domain] = select.value.split("@");
      return submit("prepareMail", { ID: point.ID, Path: "homedir/mail/" + domain + "/" + user });
    },
    "primary",
    "mail",
  );
  modal(
    "mail",
    t("email_recovery"),
    el("p", "modal-note", active.Name + " · " + when(point.Time)),
    el("label", "mail-field", t("mailbox_in_this_backup"), select),
    el("p", "", t("prepare_the_mailbox_then_choose_a")),
    div(
      "actions",
      btn(t("cancel"), () => $("dialog").close()),
      prepare,
    ),
  );
}
async function mailReview(job) {
  const seq = ++browseID;
  modal("mail", t("recover_messages"), el("p", "", t("checking_available_mailboxes")));
  const { Mail } = await api("mailReview", { ID: job.ID });
  if (seq !== browseID || !$("dialog").open) return;
  const [domain, user] = job.Path.slice("homedir/mail/".length).split("/");
  const source = user + "@" + domain;
  if (!Mail.Targets?.length) {
    modal("mail", t("recover_messages"), el("p", "", t("theres_no_active_destination_mailbox_create")));
    return;
  }
  const folders = el("select", ""),
    targets = el("select", "");
  folders.append(new Option(t("whole_mailbox") + " · " + messageCount(job.Messages), ""));
  for (const f of Mail.Folders)
    folders.append(new Option(f.Name + " · " + messageCount(f.Messages) + " · " + bytes(f.Bytes), f.Name));
  targets.append(new Option(t("choose_a_mailbox"), ""));
  for (const address of Mail.Targets) targets.append(new Option(address, address, false, address === source));
  let selectedMessage = null;
  const selection = div("message-selection");
  const find = btn(t("find_a_message"), () => openMessages(), "link", "mail");
  const overview = () => {
    modal(
      "mail",
      t("recover_messages"),
      el("p", "modal-note", source + " · " + when(point?.Time) + " · " + Mail.Format),
      el("label", "mail-field", t("messages_to_recover"), folders),
      selection,
      el("label", "mail-field", t("destination_mailbox"), targets),
      choice,
      info,
      div(
        "actions",
        btn(t("cancel"), () => $("dialog").close()),
        confirm,
      ),
    );
    update();
  };
  function openMessages() {
    if (!folders.value) {
      folders.value = Mail.Folders.find((f) => f.Name === "INBOX")?.Name || Mail.Folders[0].Name;
    }
    const folder = folders.value;
    const page = div("message-list"),
      search = el("input", "");
    search.type = "search";
    search.placeholder = t("subject_or_sender");
    search.setAttribute("aria-label", search.placeholder);
    search.maxLength = 64;
    let currentSearch = "",
      loading = false;
    const run = btn(t("search"), () => read(0), "primary");
    const back = btn(t("back"), () => overview(), "link");
    async function read(cursor) {
      if (loading) return;
      loading = true;
      run.disabled = back.disabled = true;
      page.replaceChildren(el("p", "", t("reading_messages")));
      if (!cursor) currentSearch = search.value;
      try {
        const { Page } = await api("mailMessages", {
          ID: job.ID,
          Folder: folder,
          Search: currentSearch,
          Cursor: cursor,
        });
        if (seq !== browseID || !$("dialog").open) return;
        page.replaceChildren();
        for (const msg of Page.Messages || []) {
          const title = msg.Subject || t("no_subject");
          const date = msg.Received ? when(new Date(msg.Received * 1000).toISOString()) : "";
          const pick = btn(t("select_2"), () => {
            selectedMessage = msg;
            overview();
          });
          pick.setAttribute("aria-label", t("select_3", { title }));
          page.append(
            div(
              "row",
              div(
                "grow",
                el("strong", "", title),
                el("small", "", msg.From || t("unknown_sender")),
                el("small", "", [date, bytes(msg.Bytes)].filter(Boolean).join(" · ")),
              ),
              pick,
            ),
          );
        }
        if (!Page.Messages?.length) page.append(el("p", "", t("no_messages_match_your_search")));
        if (cursor) page.append(btn(t("newest"), () => read(0), "link"));
        if (Page.Next) page.append(btn(t("older_messages"), () => read(Page.Next), "link"));
      } catch (error) {
        page.replaceChildren();
        throw error;
      } finally {
        loading = false;
        run.disabled = back.disabled = false;
      }
    }
    search.onkeydown = (e) => {
      if (e.key === "Enter") {
        e.preventDefault();
        run.click();
      }
    };
    modal(
      "mail",
      t("find_a_message"),
      el("p", "modal-note", source + " · " + folder),
      div("actions restore-filter", search, run),
      page,
      div("actions", back),
    );
    search.focus();
    return read(0);
  }
  folders.onchange = () => {
    selectedMessage = null;
    update();
  };
  const merge = el("input", "");
  merge.type = "checkbox";
  const choice = el("label", "restore-option", merge, t("merge_missing_messages_into_the_original"));
  const info = el("p", "");
  const confirm = btn(
    t("copy_to_recovery_folder"),
    () =>
      submit("restoreMail", {
        ID: job.ID,
        Target: targets.value,
        Folder: folders.value,
        MessageKey: selectedMessage?.Key,
        Merge: merge.checked,
      }),
    "primary",
  );
  function update() {
    if (selectedMessage) {
      selection.replaceChildren(
        el("strong", "", selectedMessage.Subject || t("no_subject")),
        el("small", "", selectedMessage.From || t("unknown_sender")),
        btn(
          t("clear_selection"),
          () => {
            selectedMessage = null;
            update();
          },
          "link",
        ),
      );
    } else {
      selection.replaceChildren(find);
    }
    choice.hidden = targets.value !== source;
    if (choice.hidden) merge.checked = false;
    confirm.disabled = !targets.value;
    confirm.textContent = selectedMessage
      ? merge.checked
        ? t("merge_one_message")
        : t("copy_one_message")
      : merge.checked
        ? t("merge_missing_messages")
        : t("copy_to_recovery_folder");
    info.textContent = merge.checked
      ? t("add_missing_messages_to_their_original")
      : t("keep_the_recovered_messages_in_a");
  }
  merge.onchange = targets.onchange = update;
  const point = state.Points?.find((p) => p.ID === job.Point);
  overview();
}
async function databases(point, Engine) {
  const seq = ++browseID;
  const title = t("databases", { value: partLabels[Engine] });
  const format = Engine === "postgres" ? t("postgresql_archive") : "SQL";
  modal("database", title, el("p", "", t("reading_the_recovery_point")));
  const { Entries } = await api("databases", { ID: point.ID, Engine });
  if (seq !== browseID || !$("dialog").open) return;
  const list = div("database-list");
  for (const n of Entries || []) {
    const data = { ID: point.ID, Path: n.Path.slice(1) };
    const name = n.Name.replace(/\.(?:sql|tar)(?:\.gz)?$/, "");
    list.append(
      div(
        "row",
        div(
          "grow",
          el("strong", "", name),
          el("small", "", bytes(n.Size) + " · " + format + (n.Name.endsWith(".gz") ? " · gzip" : "")),
        ),
        div(
          "actions",
          ...(resellerCan(Engine + "Download")
            ? [btn(t("download"), () => confirmTask("downloadDatabase", data, point), "", "down")]
            : []),
          ...(resellerCan(Engine + "Restore")
            ? [
                btn(
                  t("restore_a_database"),
                  () => confirmTask("restoreDatabase", data, point),
                  "primary",
                  "database",
                ),
              ]
            : []),
          ...(isAdmin() || (Engine === "mysql" ? state.MySQLReplace : state.PostgresReplace)
            ? [btn(t("prepare_replacement"), () => prepareDatabaseSwitch(point, Engine, name, data))]
            : []),
        ),
      ),
    );
  }
  if (!Entries?.length)
    list.append(el("p", "", t("no_supported_dumps_were_found_in", { value: partLabels[Engine] })));
  modal(
    "database",
    title,
    el("p", "modal-note", active.Name + " · " + when(point.Time) + " · " + point.ID.slice(0, 8)),
    list,
  );
}
function entryNote(n) {
  if (n.WholeFolder) return t("comes_back_with_its_folder");
  if (n.Type === "dir") return t("folder");
  return n.Type === "file" ? bytes(n.Size) : t("unsupported_item");
}
async function browse(point, path) {
  const seq = ++browseID;
  modal("folder", t("browse_files"), el("p", "", t("loading", { path })));
  const { Entries } = await api("browse", { ID: point.ID, Path: path });
  if (seq !== browseID || !$("dialog").open) return;
  const trail = div("trail");
  if (isAdmin())
    trail.append(
      btn(active.Directory ? t("directory") : t("account_package"), () => browse(point, ""), "link"),
    );
  const parts = path ? path.split("/") : [];
  parts.forEach((s, i) => {
    if (i || isAdmin()) trail.append("/");
    const name = isCustomer() && !i ? t("home_folder") : plainName(s);
    trail.append(
      i === parts.length - 1 ? name : btn(name, () => browse(point, parts.slice(0, i + 1).join("/")), "link"),
    );
  });
  const files = div("");
  files.id = "files";
  const search = el("input", "");
  search.id = "search";
  search.type = "search";
  search.placeholder = t("filter_this_folder");
  search.setAttribute("aria-label", t("filter_this_folder"));
  const entries = Entries || [];
  function draw() {
    files.replaceChildren();
    const matches = entries.filter((n) => n.Name.toLowerCase().includes(search.value.toLowerCase()));
    let cursor = 0;
    function more() {
      const end = Math.min(matches.length, cursor + 100);
      for (; cursor < end; cursor++) {
        const n = matches[cursor],
          dir = n.Type === "dir",
          p = n.Path.slice(1);
        const tools = div("actions");
        if (!n.WholeFolder && (dir || n.Type === "file")) {
          for (const [action, label] of [
            ["download", t("download")],
            ["copy", t("restore")],
          ]) {
            if (
              action === "download"
                ? resellerCan("download")
                : canRecoverHome(point, p) && (p === "homedir" || p.startsWith("homedir/"))
            )
              tools.append(btn(label, () => confirmTask(action, { ID: point.ID, Path: p }, point)));
          }
        }
        files.append(
          div(
            "row",
            icon(dir ? "folder" : "file"),
            div(
              "grow",
              dir && !n.WholeFolder
                ? btn(plainName(n.Name), () => browse(point, p), "link")
                : el("strong", "", plainName(n.Name)),
              el("small", "", entryNote(n)),
            ),
            tools,
          ),
        );
      }
      if (cursor < matches.length) {
        const b = btn(
          t("show_more"),
          () => {
            b.remove();
            more();
          },
          "link",
        );
        files.append(b);
      }
    }
    more();
    if (!matches.length)
      files.append(el("p", "", entries.length ? t("no_matching_files") : t("this_folder_is_empty")));
  }
  search.oninput = draw;
  draw();
  modal(
    "folder",
    t("browse_files"),
    el("p", "modal-note", when(point.Time) + " · " + active.Name),
    trail,
    search,
    files,
  );
}
// A download never opens as a page. What does open is the reason why it failed.
const reasons = el("iframe", "");
reasons.name = "reasons";
reasons.hidden = true;
reasons.onload = async () => {
  const page = reasons.contentDocument,
    reason = page?.body?.textContent.trim();
  if (!reason) return;
  try {
    // Ask again for a missing sign-in or code, and drop what is out of date.
    await load();
    if (!active) return; // The page asks for the code now.
    throw new Error(page.contentType === "text/plain" ? said(reason) : t("download_failed"));
  } catch (error) {
    report(error);
  }
};
document.body.append(reasons);
function download(id, extra = {}) {
  const form = el("form", "");
  form.method = "post";
  form.action = location.pathname + location.search;
  form.target = reasons.name;
  for (const [name, value] of Object.entries({ id, account: active.Name, session: sessionToken, ...extra })) {
    const input = el("input", "");
    input.type = "hidden";
    input.name = name;
    input.value = value;
    form.append(input);
  }
  document.body.append(form);
  form.submit();
  form.remove();
}
window.addEventListener("pagehide", () => {
  if (sessionToken)
    fetch(location.pathname, {
      method: "POST",
      keepalive: true,
      headers: { "Content-Type": "application/json", "X-TheBackup": "1" },
      body: JSON.stringify({ Action: "mfaLock", Session: sessionToken }),
    }).catch(() => {});
  rememberSession();
  clearAccount();
});
window.addEventListener("pageshow", (e) => {
  if (e.persisted) load().catch(report);
});
// A page can stay open for days. Somebody who comes back must not read "today"
// at the backup of yesterday. A longer task or a form in its place stays.
window.addEventListener("visibilitychange", () => {
  const old = Date.now() - asked > 300000 && ["history", "activity", "accounts"].includes(tab);
  if (old && drawn?.isConnected && !document.hidden && !occupied()) askAgain();
});
window.addEventListener("beforeunload", (e) => unsaved() && e.preventDefault());
window.addEventListener("popstate", (e) => goBack(e.state).catch(report));
load().catch(report);
