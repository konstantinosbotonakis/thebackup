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
  b.onclick = async () => {
    b.disabled = true;
    try {
      await run();
    } catch (e) {
      report(e);
    } finally {
      b.disabled = false;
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
    n.toLocaleString(locale, { maximumFractionDigits: 1 }) + " " + ["B", "KiB", "MiB", "GiB", "TiB", "PiB"][i]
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
let sessionToken = "",
  sessionTimer;
let accounts = [],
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
  });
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
    const plain = response.headers.get("Content-Type")?.startsWith("text/plain");
    const error = new Error(
      plain
        ? said((await response.text()).trim())
        : t("request_failed_refresh_the_page_to", { status: response.status }),
    );
    error.status = response.status;
    throw error;
  }
  return response.json();
}
function notice(text = "", bad = false) {
  $("notice").className = bad ? "bad" : "";
  $("notice").replaceChildren(text);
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
  selected.clear();
  $("dialog").close();
  for (const id of ["body", "view", "nav", "subnav", "security", "role", "account"]) $(id).replaceChildren();
  $("account").hidden = true;
  document.title = t("access_denied") + " · TheBackup";
  if (err) err.message = t("account_access_is_no_longer_available");
}
function report(err) {
  if (err.locked) return;
  if (err.privacy) return requestNotices(err.privacy);
  if (active?.Role === "Reseller" && [401, 403].includes(err.status)) clearAccount(err);
  $("view").inert = false;
  $("nav").inert = false;
  if ($("dialog").open) $("dialog").close();
  $("view").setAttribute("aria-busy", "false");
  notice(err.message || t("unable_to_reach_the_backup_service"), true);
  $("notice").append(
    btn(
      t("refresh"),
      () => {
        notice();
        return load();
      },
      "link",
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
function rememberView() {
  try {
    sessionStorage.setItem(viewKey, JSON.stringify({ tab, account: active?.Name }));
  } catch {
    // Storage can be blocked. The page then opens at its usual start.
  }
}
async function load(name = active?.Name ?? lastView().account, next = tab || lastView().tab) {
  clearTimeout(timer);
  const seq = ++revision;
  if (active && name !== active.Name) {
    $("view").inert = true;
    $("nav").inert = true;
  }
  $("view").setAttribute("aria-busy", "true");
  let list, chosen, detail, secure;
  try {
    const summary = await api("list");
    secure = summary.SecurityEnabled;
    list = summary.Accounts || [];
    if (seq !== revision) return;
    chosen = list.find((a) => a.Name === name) || list[0];
    if (chosen) chosen.PrivacyEnabled = summary.PrivacyEnabled;
    detail = chosen ? await api("status", {}, chosen.Name) : null;
  } catch (error) {
    if (seq !== revision) return;
    if (error.status === 403 || error.status === 401) {
      clearAccount(error);
    }
    throw error;
  }
  if (seq !== revision) return;
  if (chosen?.Name !== active?.Name) openPoint = allPoints = undefined;
  accounts = list;
  state = detail?.State || { Recovery: detail?.Recovery };
  state.Protection = detail?.Protection;
  if (chosen) chosen.HoldApproval = detail?.HoldApproval;
  if (chosen) chosen.Rights = detail?.Rights;
  if (chosen) chosen.Held = !!detail?.Recovery;
  active = chosen;
  $("view").inert = false;
  $("nav").inert = false;
  tab = next || (accounts.length > 1 ? "accounts" : "history");
  if ((active?.Held || active?.Changed) && !["accounts", "vault", "queue", "storage"].includes(tab))
    tab = "history";
  if (!active && !setupTabs.includes(tab)) tab = "accounts";
  if (active && adminTabs.includes(tab) && !isAdmin()) tab = "history";
  accountMenu();
  $("role").textContent = active?.Pilot ? t("pilot") : active?.Role === "Reseller" ? t("reseller") : "";
  if (active?.Pilot) $("security").replaceChildren();
  else securityControls(secure);
  render();
}
function render() {
  clearTimeout(timer);
  rememberView();
  $("view").setAttribute("aria-busy", "false");
  renderMenu();
  document.title =
    (active?.Held && tab === "history" ? t("recovery_review") : tabs[tab] || t("accounts")) + " · TheBackup";
  $("view").replaceChildren();
  if (tab === "storage") {
    storageView().catch(report);
    return;
  }
  if (!active && tab === "plans") return sharedPlanList();
  if (!active) {
    $("view").append(
      div(
        "panel empty setup",
        icon("accounts"),
        el("h1", "", t("enrol_your_first_account")),
        el("p", "", t("choose_a_cpanel_account_or_create")),
        div(
          "actions",
          btn(t("enrol_account"), enrol, "primary", "plus"),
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
    vaultView().catch(report);
    return;
  }
  if (tab === "queue") {
    queueView().catch(report);
    return;
  }
  if (active.Held && tab !== "accounts") {
    recoveryReview(state.Recovery);
    return;
  }
  if (isAdmin() && active.Changed && tab === "history") {
    accountHistories().catch(report);
    return;
  }
  if (isAdmin() && state.ExpiryHold && tab !== "accounts") $("view").append(expiryNotice());
  ({ history: points, activity: jobs, accounts: overview, plans: planList, policy: settings })[tab]();
  if (
    (working() && tab !== "policy" && tab !== "plans") ||
    (tab === "accounts" && accounts.some((a) => a.Active))
  ) {
    renderLater();
  }
}
function renderLater() {
  timer = setTimeout(() => {
    if ($("dialog").open || $("view").contains(document.activeElement)) renderLater();
    else load().catch(report);
  }, 4000);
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
  const name = data.Path === "homedir" ? t("the_home_folder") : data.Path.replace(/^homedir\//, "");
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
    const { Changes } = await api("compare", { Before: before.ID, ID: after.ID });
    const changes = Changes || [];
    output.replaceChildren(
      el(
        "p",
        "",
        (changes.length === 1
          ? t("change", { count: changes.length })
          : t("changes", { count: changes.length })) +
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
            div("grow", el("strong", "", c.Path), el("small", "", labels[c.Modifier] || c.Modifier)),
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
    t("compare_backups"),
    el("p", "", t("see_which_files_changed_between_two")),
    div(
      "actions",
      el("label", "", t("first_backup") + " ", earlier),
      el("label", "", t("second_backup") + " ", later),
      btn(t("compare"), run, "primary"),
    ),
    output,
  );
}
let filterName = "",
  filterState = "all";
const selected = new Set();
async function enrol() {
  const { Candidates, Destinations, GroupProfiles, ResellerApprovals, Rights } = await api("discover");
  if (!Destinations?.length) {
    modal(t("enrol_account"), el("p", "", t("enable_a_writable_destination_in_storage")));
    return;
  }
  if (!Candidates?.length) {
    modal(t("enrol_account"), el("p", "", t("no_other_active_cpanel_accounts_are")));
    return;
  }
  const who = el("select", ""),
    dest = el("select", "");
  for (const a of Candidates) who.append(new Option(a.Name, a.Name));
  for (const d of Destinations) dest.append(new Option(d.Name + " · " + d.Type, d.Name));
  const share = el("input", "");
  share.type = "checkbox";
  const grant = el("label", "");
  const access = div("grant-private");
  access.setAttribute("role", "status");
  share.onchange = () => {
    access.replaceChildren();
    if (!share.checked) return;
    const actions = Object.keys(resellerLabels)
      .filter((key) => Rights?.[key])
      .map((key) => el("li", "", resellerLabels[key]));
    access.append(
      el("strong", "", t("reseller_access_for", { value: who.value })),
      el("ul", "grant-review", el("li", "", t("recovery_history_and_activity")), ...actions),
      el("p", "muted", t("home_copies_and_downloads_may_contain")),
    );
  };
  who.onchange = () => {
    share.checked = false;
    share.onchange();
    const owner = Candidates[who.selectedIndex].Reseller;
    grant.hidden = !owner || !ResellerApprovals?.[who.value];
    grant.replaceChildren(share, t("link_reseller_with_the_server_defaults", { owner }));
  };
  who.onchange();
  const details = el("p", "");
  dest.onchange = () => {
    details.textContent =
      Destinations[dest.selectedIndex].Type === "LOCAL"
        ? t("this_destination_is_on_the_same")
        : t("check_the_destination_before_continuing_this");
  };
  dest.onchange();
  async function create() {
    const name = who.value;
    await api(
      "enrol",
      {
        Destination: dest.value,
        Reseller: share.checked,
        ResellerApproval: share.checked ? ResellerApprovals[name] : "",
        Approval: GroupProfiles?.[dest.value],
      },
      name,
    );
    $("dialog").close();
    await load(name, "policy");
    notice(t("enrolled_update_the_recovery_vault_before", { name }));
  }
  modal(
    t("enrol_account"),
    div(
      "settings",
      el("label", "", t("account"), who),
      el("label", "", t("destination"), dest),
      grant,
      access,
      details,
    ),
    div(
      "actions",
      btn(t("cancel"), () => $("dialog").close()),
      btn(t("create_repository"), create, "primary"),
    ),
  );
}
function overview() {
  head(
    t("accounts"),
    accounts.length === 1
      ? t("account_on_this_server", { count: accounts.length })
      : t("accounts_on_this_server", { count: accounts.length }),
    ...moreMenu(
      btn(t("refresh"), () => load()),
      ...(isAdmin()
        ? [
            ...(accounts.some(reassignable) ? [btn(t("reassign_histories"), () => reassignHistories())] : []),
            resellerButton(),
            noticesButton(),
            restoreConditionsButton(),
          ]
        : []),
    ),
    ...(isAdmin() ? [btn(t("enrol_account"), enrol, "primary", "plus")] : []),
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
  const chosen = () =>
    accounts.filter((a) => !a.Held && !a.Missing && !a.Changed && selected.has(a.Name)).map((a) => a.Name);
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
    const targets = visible().filter((a) => !a.Active && !a.Held && !a.Missing && !a.Changed);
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
        a.Name.includes(filterName.toLowerCase().trim()) &&
        {
          all: true,
          disconnected: a.Missing || a.Changed || a.HistoryCount,
          changed: a.Changed,
          previous: a.HistoryCount > 0,
          missing: a.Missing,
          held: a.Held,
          expiry: a.ExpiryHold,
          empty: !a.Latest && !a.Held,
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
    for (const a of list) {
      const check = el("input", "");
      check.type = "checkbox";
      check.disabled = !!(a.Held || a.Missing || a.Changed);
      check.checked = !a.Held && !a.Missing && !a.Changed && selected.has(a.Name);
      check.setAttribute("aria-label", t("select", { name: a.Name }));
      check.onchange = () => {
        if (check.checked) selected.add(a.Name);
        else selected.delete(a.Name);
        update();
      };
      rows.append(
        div(
          "row",
          ...(isAdmin() ? [check] : []),
          div(
            "grow",
            el("strong", "", a.Name),
            el(
              "small",
              "",
              [
                a.Directory && t("server_folder"),
                a.Held
                  ? t("review_required")
                  : a.Count === 1
                    ? t("backup_2", { count: a.Count })
                    : t("backups_2", { count: a.Count }),
                a.Copies?.length
                  ? a.Copies.length === 1
                    ? t("and_copy", { place: storageKind(a.Destination), count: a.Copies.length })
                    : t("and_copies", { place: storageKind(a.Destination), count: a.Copies.length })
                  : storageKind(a.Destination) + "",
                a.ExpiryHold && t("expiry_suspended"),
                a.HistoryCount && t("histories", { count: a.HistoryCount + 1 }),
              ]
                .filter(Boolean)
                .join(" · "),
            ),
          ),
          healthLine(a),
          div(
            "actions",
            ...((a.HistoryCount || a.Missing) && (!a.Changed || a.Held)
              ? [
                  btn(
                    t("histories_2"),
                    async () => {
                      await load(a.Name, "history");
                      if (active?.Name === a.Name) return accountHistories();
                    },
                    "",
                    "history",
                  ),
                ]
              : []),
            btn(
              a.Held || a.Missing || a.Changed ? t("review") : t("open"),
              () => load(a.Name, "history"),
              "",
              "arrow",
            ),
          ),
        ),
      );
    }
    update();
  }
  query.oninput = () => {
    filterName = query.value;
    draw();
  };
  filter.onchange = () => {
    filterState = filter.value;
    draw();
  };
  draw();
  $("view").append(div("actions filters", query, filter, ...(isAdmin() ? [pick, clear, action] : [])), rows);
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
      t("batch_results"),
      el("p", "", t("of_queued_check_activity_on_each", { queued, count: targets.length })),
      ...failures.map((item) => el("p", "", item.Account + " · " + said(item.Reason))),
      btn(t("done"), () => $("dialog").close()),
    );
  }
  modal(
    targets.length === 1
      ? t("manage_account", { count: targets.length })
      : t("manage_accounts", { count: targets.length }),
    el("p", "", targets.join(", ")),
    el("p", "", t("the_servers_queue_limits_apply_busy")),
    div(
      "actions",
      btn(t("cancel"), () => $("dialog").close()),
      btn(t("check_backups"), () => start("batchCheck")),
      btn(t("start_backups"), () => start("batchBackup"), "primary"),
    ),
  );
}
function jobs() {
  head(
    t("activity"),
    t("what_happened_with_newest_first", { name: active.Name }),
    btn(t("refresh"), () => load()),
  );
  if (!state.Jobs?.length) {
    empty(t("no_activity_yet"), t("jobs_and_download_links_will_appear"));
    return;
  }
  const rows = div("panel");
  for (const j of state.Jobs) {
    const tools = div("actions");
    if (
      isAdmin() &&
      !j.Unconfirmed &&
      !["replicate", "retention"].includes(j.Stage) &&
      ["Failed", "Cancelled", "Interrupted"].includes(j.State) &&
      ["backup", "scheduled", "check"].includes(j.Action)
    ) {
      const original = state.Plans?.find((p) => p.ID === j.PlanID);
      if (!j.PlanID)
        tools.append(btn(t("retry"), () => confirmTask(j.Action === "check" ? "check" : "backup")));
      else if (original && !original.Disabled) tools.append(btn(t("run_job"), () => runPlan(original)));
    }
    if (
      j.MailboxCreated &&
      j.Target &&
      j.State === "Completed" &&
      (isAdmin() || state.MailRecovery) &&
      state.Points?.some((p) => p.ID === j.Point && pointPart(p, "mail"))
    ) {
      tools.append(btn(t("recover_messages"), () => prepareRecreated(j), "", "mail"));
    }
    if (j.CanRestoreMail) tools.append(btn(t("choose_messages"), () => mailReview(j), "primary", "mail"));
    if (j.CanReview) tools.append(btn(t("review_changes"), () => fileReview(j), "primary", "history"));
    if (j.CanSwap)
      tools.append(btn(t("review_replacement"), () => reviewDatabaseSwitch(j, false), "primary", "database"));
    if (j.CanUndo && j.Action === "restoreDatabaseInPlace")
      tools.append(btn(t("review_undo"), () => reviewDatabaseSwitch(j, true), "", "history"));
    else if (j.CanUndo && j.Action === "restoreMailRules")
      tools.append(btn(t("undo_mail_rules"), () => reviewMailRules(j, j.RouteKind, true), "", "history"));
    else if (j.CanUndo && j.Action === "restoreForwarders")
      tools.append(btn(t("undo_forwarding"), () => forwardReview(j, true), "", "history"));
    else if (j.CanUndo && j.Action === "restoreMailbox")
      tools.append(btn(t("undo_quota_change"), () => undoMailbox(j), "", "history"));
    else if (j.CanUndo && j.Action === "restoreDBUser")
      tools.append(btn(t("undo_grants"), () => undoDBUser(j), "", "history"));
    else if (j.CanUndo && j.Action === "restoreFTP")
      tools.append(btn(t("undo_ftp_settings"), () => undoFTP(j), "", "history"));
    else if (j.CanUndo && j.Action === "restoreSSL")
      tools.append(btn(t("undo_ssl_restore"), () => undoSSL(j), "", "history"));
    else if (j.CanUndo && j.Action === "restoreCron")
      tools.append(btn(t("undo_cron_restore"), () => undoCron(j), "", "history"));
    else if (j.CanUndo && j.Action === "restoreDNS")
      tools.append(btn(t("undo_dns_restore"), () => undoDNS(j), "", "history"));
    else if (j.CanUndo) tools.append(btn(t("undo_restore"), () => confirmUndo(j), "", "history"));
    if (j.CanCancel && inProgress(j))
      tools.append(btn(t("cancel"), () => confirmTask("cancel", { ID: j.ID })));
    if (
      j.CanFetch &&
      ["download", "downloadArchive", "downloadDatabase"].includes(j.Action) &&
      j.State === "Completed" &&
      Date.now() - Date.parse(j.Finished) < 1800000
    ) {
      tools.append(btn(t("download"), () => download(j.ID), "primary", "down"));
    }
    const msg =
      j.Action === "downloadArchive" && (j.Target || j.Result)
        ? (j.Target ? " · " + t("secondary", { target: j.Target }) : "") + (j.Result ? " · " + j.Result : "")
        : j.Action === "copy" && j.Result
          ? " · ~/" + j.Result
          : j.Path
            ? " · " + j.Path
            : "";
    rows.append(
      div(
        "row",
        div(
          "",
          el("strong", "", j.LockSet ? t("download_from_protected_set") : jobTitle(j)),
          activityTime(j, msg),
          ...jobProgress(j),
          ...(j.Conditions ? [conditionReceipt(j)] : []),
          ...(j.Forwarded ? [forwardResult(j)] : []),
          ...(j.RouteKind
            ? [
                el(
                  "small",
                  "",
                  partLabels[j.RouteKind] +
                    (j.Routes ? " · " + t("verified", { routes: j.Routes }) : "") +
                    (j.CanUndo
                      ? " · " +
                        t("undo_until", {
                          date: when(new Date(Date.parse(j.Finished) + 86400000).toISOString()),
                        })
                      : ""),
                ),
              ]
            : []),
          ...(["restoreMailbox", "undoMailbox"].includes(j.Action) && j.Target ? [mailboxResult(j)] : []),
          ...(["restoreDBUser", "undoDBUser"].includes(j.Action) && j.Target ? [dbUserResult(j)] : []),
          ...(["restoreFTP", "undoFTP"].includes(j.Action) && j.Target ? [ftpResult(j)] : []),
          ...(["restoreSSL", "undoSSL"].includes(j.Action) && j.Target
            ? [
                el(
                  "small",
                  "",
                  j.Target +
                    (j.State === "Completed" ? " · " + t("local_https_verified") : "") +
                    (j.CanUndo
                      ? " · " +
                        t("undo_until", {
                          date: when(new Date(Date.parse(j.Finished) + 86400000).toISOString()),
                        })
                      : ""),
                ),
              ]
            : []),
          ...(j.Action === "restoreCron" && j.State === "Completed"
            ? [
                el(
                  "small",
                  "",
                  (j.Overwrite ? t("full_table_restored") : t("selected_jobs_added")) +
                    (j.CanUndo
                      ? " · " +
                        t("undo_until", {
                          date: when(new Date(Date.parse(j.Finished) + 86400000).toISOString()),
                        })
                      : ""),
                ),
              ]
            : []),
          ...(["restoreDNS", "undoDNS"].includes(j.Action) && j.Target
            ? [
                el(
                  "small",
                  "",
                  j.Target +
                    (j.DNSChanges ? " · " + t("verified_2", { records: dnsCount(j.DNSChanges) }) : "") +
                    (j.CanUndo
                      ? " · " +
                        t("undo_until", {
                          date: when(new Date(Date.parse(j.Finished) + 86400000).toISOString()),
                        })
                      : ""),
                ),
              ]
            : []),
          ...(j.Action === "restoreDatabase" && j.Result ? [databaseResult(j)] : []),
          ...((j.Action === "restoreDatabaseInPlace" || j.Action === "undoDatabase") && j.Result
            ? [switchResult(j)]
            : []),
          ...((j.Action === "prepareMail" || j.Action === "restoreMail") && j.Path ? [mailResult(j)] : []),
          ...(j.Action === "applyFiles" && j.Result && j.CanUndo
            ? [el("small", "", t("previous_files") + " · ~/" + j.Result)]
            : []),
          ...(j.State === "Conflict" && ["applyFiles", "undoFiles"].includes(j.Action)
            ? [
                el(
                  "small",
                  "bad",
                  j.Action === "undoFiles"
                    ? t("a_restored_file_was_edited_check")
                    : t("files_changed_after_the_preview_review"),
                ),
              ]
            : []),
        ),
        el(
          "strong",
          ["Failed", "Partial", "Conflict"].includes(j.State) ? "bad" : j.State === "Completed" ? "ok" : "",
          j.State === "Partial"
            ? ["copy", "applyFiles"].includes(j.Action)
              ? t("partial") + " · " + t("unsupported_items_skipped")
              : t("partial")
            : j.Paused
              ? t("paused")
              : said(j.State),
        ),
        tools,
      ),
    );
  }
  $("view").append(rows);
}
function activityTime(j, msg) {
  const line = el("small", "sentence-case", ago(j.Created) + msg);
  line.title = when(j.Created) + " · " + t("code", { id: j.ID.slice(0, 12) });
  return line;
}
function confirmUndo(job) {
  modal(
    t("undo_file_restore_2"),
    el("p", "", active.Name + " · " + when(job.Finished)),
    el("code", "", job.Path),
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
  modal(t("review_changes"), el("p", "", t("loading_preview")));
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
            div("grow", el("code", "", item.Path)),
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
    t("review_changes"),
    el("p", "", active.Name + " · " + when(point?.Time)),
    el("code", "", job.Path),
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
        job.CanSwap ? t("verified_copy_pause_writes_and_close") : t("prepared_copy_check_activity_for_later"),
      ),
    );
  } else if (job.State === "Completed") {
    result.append(
      el(
        "small",
        "ok",
        job.Tables === 1
          ? job.Path.startsWith("mysql/")
            ? t("table_restored_review_the_copy_in", { tables: job.Tables.toLocaleString(locale) })
            : t("table_restored_review_the_copy_in_2", { tables: job.Tables.toLocaleString(locale) })
          : job.Path.startsWith("mysql/")
            ? t("tables_restored_review_the_copy_in", { tables: job.Tables.toLocaleString(locale) })
            : t("tables_restored_review_the_copy_in_2", { tables: job.Tables.toLocaleString(locale) }),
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
    t("recovery_point_details"),
    el("p", "", active.Name + " · " + when(p.Time)),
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
    div(
      "settings",
      el("label", "", t("administrator_note"), note),
      el("label", "", pin, t("protect_this_recovery_point_from_automatic")),
      details,
    ),
    div(
      "actions",
      btn(t("cancel"), () => $("dialog").close()),
      btn(
        t("save"),
        async () => {
          if (!duration.hidden && !days.reportValidity()) return;
          const Annotation = { Note: note.value, Pinned: pin.checked };
          if (pin.checked && period.value === "keep") Annotation.Until = mark.Until;
          await api("annotate", {
            ID: p.ID,
            Annotation,
            PreviousMark: mark,
            PinDays: duration.hidden ? 0 : days.valueAsNumber,
          });
          $("dialog").close();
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
    el("h2", "subhead", t("more_settings")),
    div(
      "panel more-settings",
      ...(active.Directory || active.Pilot
        ? []
        : [
            more(
              t("what_the_customer_can_do"),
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
  const values = () =>
    JSON.stringify(
      [...form.querySelectorAll("input, select")].map((i) =>
        ["checkbox", "radio"].includes(i.type) ? i.checked : i.value,
      ),
    );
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
  form.oninput = form.onchange = check;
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
function modal(title, ...items) {
  const h = el("h2", "", title);
  h.id = "modalTitle";
  $("body").replaceChildren(h, ...items);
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
  const children = [el("p", "", details[1])];
  if (point)
    children.push(
      el("p", "", active.Name + " · " + when(point.Time) + " · " + point.ID.slice(0, 8)),
      el("code", "", data.Path),
    );
  children.push(
    div(
      "actions",
      btn(t("go_back"), () => $("dialog").close()),
      btn(details[2], () => submit(action, data), "primary"),
    ),
  );
  modal(details[0], ...children);
}
async function submit(action, data) {
  const account = active.Name,
    seq = browseID;
  try {
    await api(action, { ...data, Enqueue: true }, account);
  } catch (error) {
    if (!error.review || data.Acceptance) throw error;
    if (seq !== browseID || !$("dialog").open || active?.Name !== account) return;
    confirmConditions(account, action, data, error.review);
    return;
  }
  if (active?.Name !== account) return;
  $("dialog").close();
  notice();
  await load(active.Name, action === "restoreMissing" ? "history" : "activity");
}
const messageCount = (n) =>
  n === 1 ? t("message", { n: n.toLocaleString(locale) }) : t("messages", { n: n.toLocaleString(locale) });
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
    : t("recovered", { messages: messageCount(job.Messages) });
  return el("small", "ok", summary + " · " + path);
}
async function mailboxes(point) {
  const seq = ++browseID;
  modal(t("email_recovery"), el("p", "", t("reading_mailbox_names")));
  const { Mailboxes = [] } = await api("mailboxes", { ID: point.ID });
  if (seq !== browseID || !$("dialog").open) return;
  if (!Mailboxes.length) {
    modal(t("email_recovery"), el("p", "", t("no_individual_mailboxes_were_found_in")));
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
    t("email_recovery"),
    el("p", "", active.Name + " · " + when(point.Time)),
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
  modal(t("recover_messages"), el("p", "", t("checking_available_mailboxes")));
  const { Mail } = await api("mailReview", { ID: job.ID });
  if (seq !== browseID || !$("dialog").open) return;
  const [domain, user] = job.Path.slice("homedir/mail/".length).split("/");
  const source = user + "@" + domain;
  if (!Mail.Targets?.length) {
    modal(t("recover_messages"), el("p", "", t("theres_no_active_destination_mailbox_create")));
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
      t("recover_messages"),
      el("p", "", source + " · " + when(point?.Time) + " · " + Mail.Format),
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
                el("small", "", date + " · " + bytes(msg.Bytes)),
              ),
              pick,
            ),
          );
        }
        if (!Page.Messages?.length) page.append(el("p", "", t("no_messages_match_your_search")));
        if (cursor) page.append(btn(t("newest"), () => read(0), "link"));
        if (Page.Next) page.append(btn(t("older_messages"), () => read(Page.Next), "link"));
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
      t("find_a_message"),
      el("p", "", source + " · " + folder),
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
  modal(title, el("p", "", t("reading_the_recovery_point")));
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
                  t("restore_a_copy"),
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
  modal(title, el("p", "", active.Name + " · " + when(point.Time) + " · " + point.ID.slice(0, 8)), list);
}
async function browse(point, path) {
  const seq = ++browseID;
  modal(t("browse_files"), el("p", "", t("loading", { path })));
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
    trail.append(
      i === parts.length - 1 ? s : btn(s, () => browse(point, parts.slice(0, i + 1).join("/")), "link"),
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
        if (dir || n.Type === "file") {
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
              dir ? btn(n.Name, () => browse(point, p), "link") : el("strong", "", n.Name),
              el("small", "", n.Type === "file" ? bytes(n.Size) : dir ? t("folder") : n.Type),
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
  modal(t("browse_files"), el("p", "", when(point.Time) + " · " + active.Name), trail, search, files);
}
function download(id, extra = {}) {
  const form = el("form", "");
  form.method = "post";
  form.action = location.pathname + location.search;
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
load().catch(report);
