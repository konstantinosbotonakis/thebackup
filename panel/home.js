// Four menu items. Related pages sit together as sections under one item.
const menu = { history: "Backups", activity: "Activity", storage: "Storage", policy: "Settings" };
const sections = {
  activity: { activity: "This account", queue: "Server queue" },
  storage: { storage: "Save locations", vault: "Recovery vault" },
  policy: { policy: "This account", plans: "Backup jobs" },
};
function canOpen(key) {
  if (active?.Pilot) return ["history", "activity", "queue", "policy", "storage"].includes(key);
  if (!active) return setupTabs.includes(key);
  if (adminTabs.includes(key) && !isAdmin()) return false;
  if (active.Held || active.Changed) return ["accounts", "history", "vault", "queue", "storage"].includes(key);
  return key !== "accounts" || accounts.length > 1 || isAdmin();
}
function renderMenu() {
  const link = (key, title, current) => {
    const b = btn(title, () => {
      notice();
      if (tab === "queue" && key !== tab) return load(active.Name, key);
      tab = key;
      render();
    });
    if (current) b.setAttribute("aria-current", "page");
    return b;
  };
  const items = [],
    sub = [];
  for (const [key, title] of Object.entries(active ? menu : { accounts: "Start", ...menu })) {
    const names = sections[key] || { [key]: title };
    const open = Object.keys(names).filter(canOpen);
    if (!open.length) continue;
    const here = open.includes(tab);
    const label =
      key !== "history" ? title : active?.Held ? "Recovery review" : active?.Changed ? "Account histories" : title;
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
    const r = button.getBoundingClientRect();
    box.style.top = r.bottom + 6 + "px";
    box.style.right = Math.max(8, document.documentElement.clientWidth - r.right) + "px";
  };
  box.onclick = (event) => {
    if (event.target.closest("button")) box.hidePopover();
  };
  return box;
}
function moreMenu(...items) {
  if (!items.length) return [];
  const button = el("button", "", "More", icon("chevron"));
  button.type = "button";
  return [button, attachMenu(button, () => items)];
}

const relative = new Intl.RelativeTimeFormat("en", { numeric: "auto" });
const clockOf = (t) => new Date(t).toLocaleTimeString(undefined, { timeStyle: "short" });
function daysFrom(t) {
  const midnight = (d) => new Date(d.getFullYear(), d.getMonth(), d.getDate());
  return Math.round((midnight(new Date(t)) - midnight(new Date())) / 86400000);
}
function ago(t) {
  const minutes = (Date.parse(t) - Date.now()) / 60000;
  if (minutes > -1) return "just now";
  if (minutes > -60) return relative.format(Math.round(minutes), "minute");
  if (daysFrom(t) === 0) return relative.format(Math.round(minutes / 60), "hour");
  return daysFrom(t) > -14 ? relative.format(daysFrom(t), "day") : dayName(t);
}
function dayName(t) {
  const days = daysFrom(t);
  if (days === 0) return "Today";
  if (days === -1) return "Yesterday";
  const year = new Date(t).getFullYear() === new Date().getFullYear() ? undefined : "numeric";
  return new Date(t).toLocaleDateString("en-GB", { weekday: "short", day: "numeric", month: "short", year });
}
function soon(t) {
  const days = daysFrom(t);
  const day =
    days === 0
      ? "today"
      : days === 1
        ? "tomorrow"
        : days < 7
          ? new Date(t).toLocaleDateString("en-GB", { weekday: "long" })
          : dayName(t);
  return day + " at " + clockOf(t);
}
const shortTime = (t) =>
  daysFrom(t) === 0 ? clockOf(t) : daysFrom(t) === -1 ? "yesterday" : dayName(t);

// One plain sentence per account, worst news first.
function accountHealth(a) {
  if (a.Held) return ["bad", "Recovery on hold"];
  if (a.Changed) return ["bad", "Username reused"];
  if (a.Missing) return ["bad", "Account missing"];
  if (a.Active) return ["busy", "Working now"];
  if (a.Failed) return ["bad", "The last job needs attention"];
  if (!a.Latest) return ["none", "No backup yet"];
  if (!a.Full) return ["warn", "Partial backups only"];
  return ["ok", "Backed up " + ago(a.Full.Time)];
}
function accountMenu() {
  const old = $("account").nextElementSibling;
  if (old?.classList.contains("menu")) old.remove();
  const button = $("account");
  button.hidden = !active;
  if (!active) return;
  const single = accounts.length < 2 && !canOpen("accounts");
  button.replaceChildren(active.Name, ...(single ? [] : [icon("chevron")]));
  button.setAttribute("aria-label", "Account " + active.Name);
  button.disabled = single;
  if (single) return;
  const box = attachMenu(button, () => {
    const rows = div("menu-accounts");
    const find = el("input", "");
    find.type = "search";
    find.placeholder = "Find an account";
    find.setAttribute("aria-label", find.placeholder);
    find.oninput = () => {
      const match = accounts.filter((a) => a.Name.includes(find.value.toLowerCase().trim()));
      rows.replaceChildren(
        ...match.slice(0, 40).map((a) => {
          const [mood, text] = accountHealth(a);
          const item = btn(
            "",
            () => {
              notice();
              const keep = tab === "queue" ? "activity" : tab === "accounts" ? "history" : tab;
              return load(a.Name, keep);
            },
            "menu-account",
          );
          item.append(el("i", "dot " + mood), div("", el("strong", "", a.Name), el("small", "", text)));
          if (a.Name === active.Name) item.setAttribute("aria-current", "true");
          return item;
        }),
        ...(match.length > 40 ? [el("p", "muted", match.length - 40 + " more. Type to narrow the list.")] : []),
        ...(!match.length ? [el("p", "muted", "No matching accounts.")] : []),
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
              btn("All accounts", () => {
                notice();
                return load(active.Name, "accounts");
              }),
              ...(isAdmin() ? [btn("Enrol account", enrol)] : []),
            ),
          ]
        : []),
    ];
  });
  button.after(box);
}

// Say only what the recorded results support. Customers never see advice
// about storage they cannot change.
function safety() {
  const info = state.Protection || {},
    copies = info.Copies || [],
    last = active.Full || active.Latest,
    job = working(),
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
  const next = info.Next ? " Next one " + soon(info.Next) + "." : "";
  const mayBackUp = !active.HoldApproval && (admin || state.OnDemand);
  const backUp = (label = "Back up now") => mayBackUp && btn(label, () => confirmTask("backup"));
  const progress = () =>
    btn("See progress", () => {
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
  const own = admin ? active.Name : "Your site";

  if (backup || copying) {
    const waiting = job.State !== "Running";
    return view(
      waiting ? "A backup is waiting" : copying ? "Updating the second copy" : "Backing up now",
      waiting
        ? "It starts when the job before it finishes."
        : "Started " + ago(job.Started) + ". You can close this page.",
      progress(),
      !last && !copying ? "busy" : copying || waiting ? "live" : "busy",
      copying && !waiting ? "busy" : undefined,
    );
  }
  if (failed)
    return view(
      "The last backup failed",
      [past.Problem, last ? "You can still go back to " + when(last.Time) + "." : ""].filter(Boolean).join(" "),
      backUp("Try again"),
      "bad",
    );
  if (!last)
    return view(
      "No backup yet",
      info.Next ? "The first one runs " + soon(info.Next) + "." : "The first backup will appear here.",
      backUp("Make the first backup"),
      "off",
    );
  if (info.Old) return view("Your last backup is old", "It was made " + ago(last.Time) + "." + next, backUp(), "bad");
  if (behind.length) {
    const c = behind[0];
    return view(
      c.Time ? "The second copy is behind" : "The second copy has no backups yet",
      c.Time
        ? "Your main backup is fine. The copy was last updated " + ago(c.Time) + "."
        : "Your main backup is fine. Copy the existing backups to finish the setup.",
      btn(c.Time ? "Update the copy" : "Copy existing backups", () => confirmTask("sync")),
    );
  }
  if (admin && !away)
    return view(
      "Backed up, but only on this server",
      "If the server is lost, these backups are lost too." +
        (info.Next ? next : " Automatic backups are also off."),
      btn("Add a second copy", () => addLocation({ copy: true })),
    );
  if (admin && !info.Next)
    return view(
      "Backed up, but not automatically",
      "Last backup " + ago(last.Time) + ". Set a schedule so you do not have to remember.",
      btn("Set a schedule", () => {
        tab = "policy";
        render();
      }),
    );
  return view(
    own + (admin ? " is safe" : " is backed up"),
    "Last backup " + ago(last.Time) + (copies.length && !copies.some((c) => c.Behind) ? ", also kept in a second place." : ".") + next,
    backUp(),
  );
}
function safetyPicture(now) {
  const copies = state.Protection?.Copies || [],
    last = active.Full || active.Latest,
    local = active.Destination === "LOCAL";
  const node = (symbol, title, note, ghost) =>
    div("link-node" + (ghost ? " ghost" : ""), icon(symbol), div("", el("strong", "", title), el("small", "", note)));
  const wire = (phase) => {
    const line = div(
      "link-wire",
      el("span", "link-dot"),
      ...(phase === "bad" ? [el("span", "link-badge", icon("alert"))] : []),
    );
    line.dataset.phase = phase;
    return line;
  };
  const place = (kind) => (kind ? storageKind(kind) + ", " : "");
  const newest = copies.map((c) => c.Time).filter(Boolean).sort()[0];
  const parts = [
    node("site", active.Name, active.Directory ? "Server folder" : "Live account"),
    wire(now.main),
    node(
      local ? "server" : "box",
      "Main backup",
      place(active.Destination) + (last ? shortTime(last.Time) : "empty"),
      !last,
    ),
  ];
  if (copies.length || isAdmin())
    parts.push(
      wire(now.copy),
      node(
        copies[0]?.Kind === "local" ? "folder" : "box",
        copies.length > 1 ? copies.length + " more copies" : "Second copy",
        !copies.length
          ? "Not set up"
          : (copies.length === 1 ? place(copies[0].Kind) : "") + (newest ? shortTime(newest) : "empty"),
        !copies.length,
      ),
    );
  const map = div("safety-map" + (parts.length === 3 ? " short" : ""), ...parts);
  map.setAttribute("aria-hidden", "true");
  return map;
}

const choiceGroups = {
  files: { title: "Files", note: "Home folder and websites", symbol: "folder" },
  email: { title: "Email", note: "Messages and settings", symbol: "mail" },
  databases: { title: "Databases", note: "Data and users", symbol: "database" },
  other: { title: "Other", note: "DNS, SSL, cron and FTP", symbol: "dns" },
};
// List what this backup can restore for the current user.
function restoreChoices(p) {
  const can = (flag) => isAdmin() || state[flag];
  const choices = [];
  const add = (group, allowed, title, note, symbol, run) => {
    if (allowed) choices.push({ group, title, note, symbol, run });
  };
  const files = canRecoverHome(p, "homedir") && pointFiles(p);
  add("files", files, "Files", "The home folder and websites", "folder", () =>
    confirmTask("copy", { ID: p.ID, Path: "homedir" }, p),
  );
  if (active.Directory || active.HoldApproval || active.Pilot) return choices;
  add("email", pointPart(p, "mail") && can("MailRecovery"), "Email", "Messages in each mailbox", "mail", () =>
    mailboxes(p),
  );
  add(
    "email",
    p.MailboxIndex && can("MailboxRecovery"),
    "Mailbox settings",
    "Addresses, passwords and quotas",
    "accounts",
    () => mailboxSettings(p),
  );
  add(
    "email",
    p.ForwardIndex && (can("ForwardRecovery") || can("DomainForwardRecovery")),
    "Forwarders",
    "Address and domain forwarding",
    "forward",
    () => forwardReview(p),
  );
  choices.push(...mailRuleChoice(p).map((c) => ({ ...c, group: "email" })));
  for (const [engine, name, data, users, index] of [
    ["mysql", "MySQL", "DatabaseRecovery", "MySQLUsers", "MySQLUserIndex"],
    ["postgres", "PostgreSQL", "PostgresRecovery", "PostgresUsers", "PostgresUserIndex"],
  ]) {
    add("databases", pointPart(p, engine) && can(data), name + " databases", "Tables and data", "database", () =>
      databases(p, engine),
    );
    add("databases", p[index] && can(users), name + " users", "Logins and privileges", "accounts", () =>
      databaseUsers(p, engine),
    );
  }
  add("other", pointPart(p, "dns") && can("DNSRecovery"), "DNS", "Zone records", "dns", () => dnsZones(p));
  add("other", pointPart(p, "ssl") && can("SSLRecovery"), "SSL", "Website certificates", "lock", () => sslReview(p));
  add("other", pointPart(p, "cron") && can("CronRecovery"), "Cron jobs", "Scheduled commands", "cron", () =>
    cronReview(p),
  );
  add("other", p.FTPIndex && can("FTPRecovery"), "FTP accounts", "Logins and folders", "ftp", () => ftpReview(p));
  return choices;
}
function openRestore(p, choices) {
  if (choices.length === 1) return choices[0].run();
  const picture = restorePicture(p);
  modal("What do you want to restore?", div("places", ...choices.map((c) => place(c, c.run))));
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
              place(choiceGroups[g], () => openRestore(p, choices.filter((c) => c.group === g))),
            ),
          ),
        ]
      : []),
    div(
      "actions",
      ...(choices.length ? [btn("Restore", () => openRestore(p, choices), "primary", "history")] : []),
      ...(pointFiles(p) && resellerCan("browse")
        ? [btn("Browse files", () => browse(p, active.Directory ? "" : "homedir"), "", "folder")]
        : []),
      ...(admin || (pointFiles(p) && resellerCan("download"))
        ? [btn("Download", () => archiveDownload(p), "", "down")]
        : []),
      ...(admin ? [btn(pinned ? "Change protection" : "Protect or add a note", () => annotate(p), "link")] : []),
    ),
    el(
      "p",
      "muted point-facts",
      [
        pointLabel(p),
        bytes(p.Bytes),
        p.Files.toLocaleString("en") + (p.Files === 1 ? " file" : " files"),
        "Code " + p.ID.slice(0, 12),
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
            [p.Partial || p.PlanID ? pointLabel(p) : "", p.Added ? bytes(p.Added) + " of changes" : "No changes"]
              .filter(Boolean)
              .join(" · "),
          ),
          ...(state.Notes?.[p.ID]?.Pinned ? [el("span", "point-lock", icon("lock"), "Protected")] : []),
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
    "Show " + (list.length - 5) + (list.length === 6 ? " older backup" : " older backups"),
    () => {
      allPoints = true;
      draw();
      more.remove();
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
        div("", el("h1", "", now.title), el("p", "", now.text)),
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
  const mayBackUp = !active.HoldApproval && (isAdmin() || state.OnDemand);
  $("view").append(
    div(
      "list-head",
      el("h2", "", "Go back to"),
      div(
        "actions",
        ...(mayBackUp && now.action?.textContent !== "Back up now" && !working()
          ? [btn("Back up now", () => confirmTask("backup"), "", "plus")]
          : []),
        ...moreMenu(
          btn("Refresh", () => load()),
          ...(comparable.length > 1 ? [btn("Compare two backups", () => compare(comparable))] : []),
          ...(isAdmin() && (active.HistoryCount || active.Missing) ? [historyAccessButton()] : []),
          ...(active.PrivacyEnabled ? [btn("Privacy and terms", viewNotices)] : []),
        ),
      ),
    ),
  );
  if (!list.length) return empty("Nothing to go back to yet", "Each backup appears here as a day you can return to.");
  $("view").append(...pointRows(list));
}
