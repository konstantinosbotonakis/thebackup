// Four menu items. Related pages sit together as sections under one item.
const menu = { history: t("backups"), activity: t("activity"), storage: t("storage"), policy: t("settings") };
const sections = {
  activity: { activity: t("this_account"), queue: t("whole_server") },
  storage: { storage: t("save_locations"), vault: t("recovery_vault") },
  policy: { policy: t("this_account"), plans: t("backup_jobs") },
};
function canOpen(key) {
  if (!active) return setupTabs.includes(key);
  if (adminTabs.includes(key) && !isAdmin()) return false;
  if (active.Pilot) return ["history", "activity", "queue", "policy", "storage", "vault"].includes(key);
  if (active.Held || active.Changed || active.Damaged)
    return ["accounts", "history", "vault", "queue", "storage"].includes(key);
  return key !== "accounts" || accounts.length > 1 || isAdmin();
}
// Settings that were changed but not saved are not dropped without a word.
// The settings show a bar for that. The forms of jobs and filters always show
// theirs, so they are compared with what they started from.
const fieldValues = (form) =>
  JSON.stringify(
    [...form.querySelectorAll("input, select, textarea")].map((i) =>
      ["checkbox", "radio"].includes(i.type) ? i.checked : i.value,
    ),
  );
let formStart;
const watchForm = () => (formStart = fieldValues($("view")));
const unsaved = () =>
  !!$("view").querySelector(".settings-save:not([hidden])") ||
  (!!$("view").querySelector(".plan-save") && fieldValues($("view")) !== formStart);
function leave(go) {
  if (!unsaved()) return go();
  modal(
    "policy",
    t("you_have_unsaved_changes"),
    el("p", "", t("they_are_lost_when_you_leave")),
    div(
      "actions",
      btn(t("stay_here"), () => $("dialog").close(), "primary"),
      btn(t("leave_without_saving"), () => {
        $("dialog").close();
        $("view").querySelector(".settings-save, .plan-save").remove();
        return go();
      }),
    ),
  );
}
function renderMenu() {
  const link = (key, title, current) => {
    const b = btn(title, () =>
      leave(() => {
        notice();
        if (tab === "queue" && key !== tab) return load(active.Name, key);
        tab = key;
        render();
      }),
    );
    if (current) b.setAttribute("aria-current", "page");
    return b;
  };
  const items = [],
    sub = [];
  for (const [key, title] of Object.entries(active ? menu : { accounts: t("start"), ...menu })) {
    const names = sections[key] || { [key]: title };
    const open = Object.keys(names).filter(canOpen);
    if (!open.length) continue;
    const here = open.includes(tab);
    const label =
      key !== "history"
        ? title
        : active?.Held
          ? t("recovery_review")
          : active?.Changed
            ? t("account_histories")
            : title;
    items.push(link(open[0], label, here));
    if (here && open.length > 1) sub.push(...open.map((name) => link(name, names[name], name === tab)));
  }
  $("nav").replaceChildren(...items);
  $("subnav").replaceChildren(...sub);
}

// A small menu under a button. The browser closes it on Escape or on a click
// anywhere else.
function attachMenu(button, build) {
  const box = div("menu");
  box.popover = "auto";
  button.popoverTargetElement = box;
  box.onbeforetoggle = (event) => {
    if (event.newState !== "open") return;
    box.replaceChildren(...build());
    // Open to the side of the button that has more room.
    const r = button.getBoundingClientRect(),
      below = innerHeight - r.bottom,
      up = below < 300 && r.top > below;
    box.style.top = up ? "auto" : r.bottom + 6 + "px";
    box.style.bottom = up ? innerHeight - r.top + 6 + "px" : "auto";
    box.style.maxHeight = Math.min(520, (up ? r.top : below) - 14) + "px";
    box.style.right = Math.max(8, document.documentElement.clientWidth - r.right) + "px";
  };
  // Close first. A window that the button opens then returns the keyboard to
  // the menu's own button.
  box.addEventListener("click", (event) => event.target.closest("button") && box.hidePopover(), true);
  return box;
}
function moreMenu(...items) {
  if (!items.length) return [];
  const button = el("button", "", t("more"), icon("chevron"));
  button.type = "button";
  return [button, attachMenu(button, () => items)];
}

const relative = new Intl.RelativeTimeFormat(locale, { numeric: "auto" });
const clockOf = (time) => new Date(time).toLocaleTimeString(locale, { timeStyle: "short", hourCycle: "h23" });
function daysFrom(time) {
  const midnight = (d) => new Date(d.getFullYear(), d.getMonth(), d.getDate());
  return Math.round((midnight(new Date(time)) - midnight(new Date())) / 86400000);
}
function ago(time) {
  const minutes = (Date.parse(time) - Date.now()) / 60000;
  if (minutes > -1) return t("just_now");
  if (minutes > -60) return relative.format(Math.round(minutes), "minute");
  if (daysFrom(time) === 0) return relative.format(Math.round(minutes / 60), "hour");
  return daysFrom(time) > -14 ? relative.format(daysFrom(time), "day") : dayName(time);
}
function dayName(time) {
  const days = daysFrom(time);
  if (days === 0) return t("today");
  if (days === -1) return t("yesterday");
  const year = new Date(time).getFullYear() === new Date().getFullYear() ? undefined : "numeric";
  return new Date(time).toLocaleDateString(locale, {
    weekday: "short",
    day: "numeric",
    month: "short",
    year,
  });
}
function soon(time) {
  const days = daysFrom(time);
  const day =
    days === 0
      ? t("today_2")
      : days === 1
        ? t("tomorrow")
        : days < 7
          ? new Date(time).toLocaleDateString(locale, { weekday: "long" })
          : dayName(time);
  return t("at", { day, time: clockOf(time) });
}
const shortTime = (time) =>
  daysFrom(time) === 0 ? clockOf(time) : daysFrom(time) === -1 ? t("yesterday_2") : dayName(time);

// One plain sentence per account, worst news first.
function accountHealth(a) {
  if (a.Damaged) return ["bad", t("damaged_account")];
  if (a.Held) return ["bad", t("recovery_on_hold")];
  if (a.Changed) return ["bad", t("username_reused")];
  if (a.Missing) return deletedHealth(a);
  if (a.Active) return ["busy", t("working_now")];
  if (a.Off) return ["none", t("backups_are_off")];
  if (a.Suspended) return ["none", t("suspended_backups_paused")];
  if (a.Failed) return ["bad", t("the_last_job_needs_attention")];
  if (!a.Latest) return ["none", t("no_backup_yet")];
  if (!a.Full) return ["warn", t("partial_backups_only")];
  return ["ok", t("backed_up", { time: ago(a.Full.Time) })];
}
function accountMenu() {
  const old = $("account").nextElementSibling;
  if (old?.classList.contains("menu")) old.remove();
  const button = $("account");
  button.hidden = !active;
  if (!active) return;
  const single = accounts.length < 2 && !canOpen("accounts");
  button.replaceChildren((single && active.Domain) || active.Name, ...(single ? [] : [icon("chevron")]));
  button.setAttribute("aria-label", t("account_2", { name: active.Name }));
  button.disabled = single;
  if (single) return;
  const box = attachMenu(button, () => {
    const rows = div("menu-accounts");
    const find = el("input", "");
    find.type = "search";
    find.placeholder = t("find_an_account");
    find.setAttribute("aria-label", find.placeholder);
    find.oninput = () => {
      const match = accounts.filter((a) => findable(a).includes(find.value.toLowerCase().trim()));
      rows.replaceChildren(
        ...match.slice(0, 40).map((a) => {
          const [mood, text] = accountHealth(a);
          const item = btn(
            "",
            () =>
              leave(() => {
                notice();
                const keep = tab === "queue" ? "activity" : tab === "accounts" ? "history" : tab;
                return load(a.Name, keep);
              }),
            "menu-account",
          );
          item.append(el("i", "dot " + mood), div("", el("strong", "", a.Name), el("small", "", text)));
          if (a.Name === active.Name) item.setAttribute("aria-current", "true");
          return item;
        }),
        ...(match.length > 40
          ? [el("p", "muted", t("more_type_to_narrow_the_list", { count: match.length - 40 }))]
          : []),
        ...(!match.length ? [el("p", "muted", t("no_matching_accounts"))] : []),
      );
    };
    find.oninput();
    return [
      ...(accounts.length > 6 ? [find] : []),
      rows,
      ...(canOpen("accounts")
        ? [
            div(
              "menu-foot",
              btn(t("all_accounts"), () =>
                leave(() => {
                  notice();
                  return load(active.Name, "accounts");
                }),
              ),
              ...(isAdmin() ? [chooseButton()] : []),
            ),
          ]
        : []),
    ];
  });
  button.after(box);
}

const mayBackUp = () =>
  !active.Off && !active.Suspended && !active.HoldApproval && (isAdmin() || state.OnDemand);
// Say only what the recorded results support. Customers never see advice
// about storage they cannot change.
function safety() {
  const info = state.Protection || {},
    copies = info.Copies || [],
    last = active.Full || active.Latest,
    live = working(),
    // Programs that run after a job do not count here.
    job = live && inProgress(live) ? live : state.Jobs?.find(inProgress),
    admin = isAdmin();
  const backup = ["backup", "scheduled"].includes(job?.Action),
    copying = job && (job.Action === "sync" || (backup && job.Stage === "replicate"));
  const past = state.Jobs?.find((j) => ["backup", "scheduled"].includes(j.Action) && !inProgress(j));
  const failed =
    past &&
    ["Failed", "Interrupted"].includes(past.State) &&
    (!last || Date.parse(past.Finished) > Date.parse(last.Time));
  const behind = admin ? copies.filter((c) => c.Behind) : [];
  const localMain = active.Destination === "LOCAL";
  const away = !localMain || copies.some((c) => c.Kind !== "local");
  const next = info.Next ? t("next_one", { time: soon(info.Next) }) : "";
  const say = (...sentences) => sentences.filter(Boolean).join(" ");
  const backUp = (label = t("back_up_now")) =>
    mayBackUp() && btn(label, () => confirmTask("backup"), "backs-up");
  const progress = () =>
    btn(t("see_progress"), () => {
      tab = "activity";
      render();
    });
  const view = (title, text, action, main = "live", copy) => ({
    title,
    text,
    action,
    main,
    copy: copy || (!copies.length ? "off" : behind.length ? "bad" : "live"),
  });

  if (backup || copying) {
    const waiting = job.State !== "Running";
    return view(
      waiting ? t("a_backup_is_waiting") : copying ? t("updating_the_second_copy") : t("backing_up_now"),
      waiting
        ? t("it_starts_when_the_job_before")
        : t("started_you_can_close_this_page", { time: ago(job.Started) }),
      progress(),
      !last && !copying ? "busy" : copying || waiting ? "live" : "busy",
      copying && !waiting ? "busy" : undefined,
    );
  }
  if (active.Off)
    return view(
      t("backups_are_off"),
      last ? t("no_new_backups_older_ones_stay") : t("no_backups_are_made_here"),
      admin && !active.Pilot && btn(t("switch_backups_on"), () => chooseAccounts(active.Name)),
      "off",
    );
  if (active.Suspended) return view(t("suspended_backups_paused"), t("suspended_what_happens"), false, "off");
  if (failed)
    return view(
      t("the_last_backup_failed"),
      say(said(past.Problem), last && t("you_can_still_go_back_to", { date: when(last.Time) })),
      backUp(t("try_again")),
      "bad",
    );
  if (past && savedWithGap(past))
    return view(
      t("story_database_gap"),
      say(said(past.Problem), past.Databases && t("databases_2") + ": " + past.Databases.join(", ") + "."),
      backUp(t("try_again")),
      "bad",
    );
  if (!last)
    return view(
      t("no_backup_yet"),
      info.Next ? t("the_first_one_runs", { time: soon(info.Next) }) : t("the_first_backup_will_appear_here"),
      backUp(t("make_the_first_backup")),
      "off",
    );
  if (info.Old)
    return view(
      t("your_last_backup_is_old"),
      say(t("it_was_made", { time: ago(last.Time) }), next),
      backUp(),
      "bad",
    );
  if (behind.length) {
    const c = behind[0];
    return view(
      c.Time ? t("the_second_copy_is_behind") : t("the_second_copy_has_no_backups"),
      c.Time ? t("your_main_backup_is_fine_the", { time: ago(c.Time) }) : t("your_main_backup_is_fine_copy"),
      btn(c.Time ? t("sync_copies") : t("copy_existing_backups"), () => confirmTask("sync")),
    );
  }
  if (admin && !away)
    return view(
      t("backed_up_but_only_on_this"),
      say(t("if_the_server_is_lost_these"), next || t("automatic_backups_are_also_off")),
      btn(t("add_a_second_copy"), () => addLocation({ copy: true })),
    );
  if (admin && !info.Next)
    return view(
      t("backed_up_but_not_automatically"),
      t("last_backup_set_a_schedule_so", { time: ago(last.Time) }),
      btn(t("set_a_schedule"), () => {
        tab = "policy";
        render();
      }),
    );
  return view(
    isCustomer() ? t("your_site_is_backed_up") : t("is_safe", { name: active.Name }),
    say(
      copies.length && !copies.some((c) => c.Behind)
        ? t("last_backup_also_kept_in_a", { time: ago(last.Time) })
        : t("last_backup_2", { time: ago(last.Time) }),
      next,
    ),
    backUp(),
  );
}
function safetyPicture(now) {
  const copies = state.Protection?.Copies || [],
    last = active.Full || active.Latest,
    local = active.Destination === "LOCAL";
  const node = (symbol, title, note, ghost) =>
    div(
      "link-node" + (ghost ? " ghost" : ""),
      icon(symbol),
      div("", el("strong", "", title), el("small", "", note)),
    );
  const wire = (phase) => {
    const line = div(
      "link-wire",
      el("span", "link-dot"),
      ...(phase === "bad" ? [el("span", "link-badge", icon("alert"))] : []),
    );
    line.dataset.phase = phase;
    return line;
  };
  const place = (kind, time) =>
    [kind && storageKind(kind), time ? shortTime(time) : t("empty")].filter(Boolean).join(", ");
  const newest = copies
    .map((c) => c.Time)
    .filter(Boolean)
    .sort()[0];
  const parts = [
    node("site", active.Name, active.Directory ? t("server_folder") : t("live_account")),
    wire(now.main),
    node(local ? "server" : "box", t("main_backup"), place(active.Destination, last?.Time), !last),
  ];
  if (copies.length || isAdmin())
    parts.push(
      wire(now.copy),
      node(
        copies[0]?.Kind === "local" ? "folder" : "box",
        copies.length > 1 ? t("more_copies", { count: copies.length }) : t("second_copy"),
        !copies.length ? t("not_set_up") : place(copies.length === 1 && copies[0].Kind, newest),
        !copies.length,
      ),
    );
  const map = div("safety-map" + (parts.length === 3 ? " short" : ""), ...parts);
  map.setAttribute("aria-hidden", "true");
  return map;
}

const choiceGroups = {
  files: { title: t("files"), note: t("home_folder_and_websites"), symbol: "folder" },
  email: { title: t("email"), note: t("messages_and_settings"), symbol: "mail" },
  databases: { title: t("databases_2"), note: t("data_and_users"), symbol: "database" },
  other: { title: t("other"), note: t("dns_ssl_cron_and_ftp"), symbol: "dns" },
};
// List what this backup can restore for the current user.
function restoreChoices(p) {
  const can = (flag) => isAdmin() || state[flag];
  const choices = [];
  const add = (group, allowed, title, note, symbol, run, main = false) => {
    if (allowed) choices.push({ group, title, note, symbol, run, main });
  };
  const files = canRecoverHome(p, "homedir") && pointFiles(p);
  add(
    "files",
    files,
    t("files"),
    t("the_home_folder_and_websites"),
    "folder",
    () => confirmTask("copy", { ID: p.ID, Path: "homedir" }, p),
    true,
  );
  if (active.Directory || active.HoldApproval || active.Pilot) return choices;
  add(
    "email",
    pointPart(p, "mail") && can("MailRecovery"),
    t("email"),
    t("messages_in_each_mailbox"),
    "mail",
    () => mailboxes(p),
    true,
  );
  add(
    "email",
    p.MailboxIndex && can("MailboxRecovery"),
    t("mailbox_settings"),
    t("addresses_quotas_and_restrictions"),
    "accounts",
    () => mailboxSettings(p),
  );
  add(
    "email",
    p.ForwardIndex && (can("ForwardRecovery") || can("DomainForwardRecovery")),
    t("forwarders"),
    t("address_and_domain_forwarding"),
    "forward",
    () => forwardReview(p),
  );
  choices.push(...mailRuleChoice(p).map((c) => ({ ...c, group: "email" })));
  for (const [engine, name, data, users, index] of [
    ["mysql", "MySQL", "DatabaseRecovery", "MySQLUsers", "MySQLUserIndex"],
    ["postgres", "PostgreSQL", "PostgresRecovery", "PostgresUsers", "PostgresUserIndex"],
  ]) {
    add(
      "databases",
      pointPart(p, engine) && can(data),
      t("databases_3", { name }),
      t("tables_and_data"),
      "database",
      () => databases(p, engine),
      true,
    );
    add(
      "databases",
      p[index] && can(users),
      t("users", { name }),
      t("logins_and_privileges"),
      "accounts",
      () => databaseUsers(p, engine),
    );
  }
  add("other", pointPart(p, "dns") && can("DNSRecovery"), "DNS", t("zone_records"), "dns", () => dnsZones(p));
  add("other", pointPart(p, "ssl") && can("SSLRecovery"), "SSL", t("website_certificates"), "lock", () =>
    sslReview(p),
  );
  add(
    "other",
    pointPart(p, "cron") && can("CronRecovery"),
    t("cron_jobs"),
    t("scheduled_commands"),
    "cron",
    () => cronReview(p),
  );
  add("other", p.FTPIndex && can("FTPRecovery"), t("ftp_accounts"), t("logins_and_folders"), "ftp", () =>
    ftpReview(p),
  );
  return choices;
}
function openRestore(p, choices) {
  if (choices.length === 1) return choices[0].run();
  const picture = restorePicture(p);
  modal(
    "history",
    t("what_do_you_want_to_restore"),
    el("p", "modal-note", active.Name + " · " + when(p.Time)),
    div("places", ...choices.map((c) => place(c, c.run))),
  );
  $("body").prepend(picture.element);
}

// Remember the open row while a running job refreshes the page.
let openPoint, allPoints;
function pointDetails(p) {
  const choices = restoreChoices(p),
    groups = [...new Set(choices.map((c) => c.group))],
    admin = isAdmin(),
    pinned = state.Notes?.[p.ID]?.Pinned;
  return div(
    "point-open",
    ...(groups.length > 1
      ? [
          div(
            "parts",
            ...groups.map((g) =>
              place(choiceGroups[g], () =>
                openRestore(
                  p,
                  choices.filter((c) => c.group === g),
                ),
              ),
            ),
          ),
        ]
      : []),
    div(
      "actions",
      ...(choices.length ? [btn(t("restore"), () => openRestore(p, choices), "primary", "history")] : []),
      ...(pointFiles(p) && resellerCan("browse")
        ? [btn(t("browse_files"), () => browse(p, active.Directory ? "" : "homedir"), "", "folder")]
        : []),
      ...(admin || (pointFiles(p) && resellerCan("download"))
        ? [btn(t("download"), () => archiveDownload(p), "", "down")]
        : []),
      ...(admin
        ? [btn(pinned ? t("change_protection") : t("protect_or_add_a_note"), () => annotate(p), "link")]
        : []),
    ),
    el(
      "p",
      "muted point-facts",
      [
        active.Name,
        pointLabel(p),
        bytes(p.Bytes),
        t("files_2", { files: p.Files }),
        t("code", { id: p.ID.slice(0, 12) }),
      ].join(" · "),
    ),
  );
}
function pointRows(list) {
  const rows = div("panel point-rows");
  const draw = () => {
    rows.replaceChildren(
      ...list.slice(0, allPoints ? undefined : 5).map((p) => {
        const open = p.ID === openPoint;
        const toggle = el(
          "button",
          "point",
          el("strong", "", dayName(p.Time)),
          el("span", "muted", clockOf(p.Time)),
          el(
            "span",
            "muted",
            [
              p.Partial || p.PlanID ? pointLabel(p) : "",
              p.Added ? t("of_changes", { bytes: bytes(p.Added) }) : t("no_changes"),
            ]
              .filter(Boolean)
              .join(" · "),
          ),
          ...(state.Notes?.[p.ID]?.Pinned ? [el("span", "point-lock", icon("lock"), t("protected"))] : []),
          icon("chevron"),
        );
        toggle.type = "button";
        toggle.title = when(p.Time);
        toggle.setAttribute("aria-expanded", open);
        toggle.onclick = () => {
          openPoint = open ? "" : p.ID;
          draw();
          rows.children[list.indexOf(p)].firstChild.focus({ preventScroll: true });
        };
        return div("point-row" + (open ? " open" : ""), toggle, ...(open ? [pointDetails(p)] : []));
      }),
    );
  };
  openPoint ??= list[0].ID;
  draw();
  if (allPoints || list.length <= 5) return [rows];
  const more = btn(
    list.length === 6
      ? t("show_older_backup", { count: list.length - 5 })
      : t("show_older_backups", { count: list.length - 5 }),
    () => {
      allPoints = true;
      draw();
      more.remove();
      rows.children[5].firstChild.focus({ preventScroll: true });
    },
    "link point-more",
  );
  return [rows, more];
}
function points() {
  const list = state.Points || [],
    now = safety();
  $("view").append(
    div(
      "safety",
      div(
        "safety-say",
        div(
          "",
          el("p", "safety-who", icon("site"), el("strong", "", active.Name), active.Domain || ""),
          el("h1", "", now.title),
          el("p", "", now.text),
        ),
        ...(now.action ? [now.action] : []),
      ),
      safetyPicture(now),
    ),
  );
  if (active.HoldApproval) $("view").append(missingAccountNotice(active.Name, active.HoldApproval));
  const files = resellerCan("browse") ? list.filter(pointFiles) : [];
  const groups = new Map();
  for (const p of files) groups.set(pointGroup(p), (groups.get(pointGroup(p)) || 0) + 1);
  const comparable = files.filter((p) => groups.get(pointGroup(p)) > 1);
  $("view").append(
    div(
      "list-head",
      div("", el("h2", "", t("backups_of", { name: active.Name })), el("p", "muted", t("go_back_to"))),
      div(
        "actions",
        ...(mayBackUp() && !now.action?.classList.contains("backs-up") && !working()
          ? [btn(t("back_up_now"), () => confirmTask("backup"), "", "plus")]
          : []),
        ...moreMenu(
          btn(t("refresh"), () => load()),
          ...(comparable.length > 1 ? [btn(t("compare_two_backups"), () => compare(comparable))] : []),
          ...(isAdmin() && (active.HistoryCount || active.Missing) ? [historyAccessButton()] : []),
          ...(active.PrivacyEnabled ? [btn(t("privacy_and_terms"), viewNotices)] : []),
        ),
      ),
    ),
  );
  if (!list.length) return empty(t("nothing_to_go_back_to_yet"), t("each_backup_appears_here_as_a"));
  $("view").append(...pointRows(list));
}
