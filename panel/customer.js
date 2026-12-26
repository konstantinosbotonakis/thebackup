// The page a customer opens in cPanel. It says whether the site is safe, then
// asks one question at a time: what, from when, which one and how. Every
// answer stays in the browser tab, so a refresh continues at the same step.
const askKey = "thebackup.ask";
let ask = {};
try {
  ask = JSON.parse(sessionStorage.getItem(askKey)) || {};
} catch {
  // Storage can be blocked. The page then starts with the first question.
}
function saveAsk(next) {
  ask = next;
  try {
    sessionStorage.setItem(askKey, JSON.stringify(ask));
  } catch {
    // The answers then last until the next refresh.
  }
}
const isCustomer = () => active?.Role === "Account";
const stepOf = ({ part = "", point = "", item = null }) => ({ part, point, item });
function answer(next) {
  saveAsk(next && { ...ask, ...next, account: active.Name });
  allPoints = undefined;
  notice();
  render();
  $("view").querySelector(".ask h2")?.focus({ preventScroll: true });
  $("view").querySelector(".ask")?.scrollIntoView({ block: "nearest" });
}

const engines = [
  ["mysql", "DatabaseRecovery", "MySQLReplace"],
  ["postgres", "PostgresRecovery", "PostgresReplace"],
];
const databaseEngines = (p) => engines.filter(([engine, may]) => state[may] && pointPart(p, engine));
// Settings that the administrator allowed on top of the three usual parts.
const otherChoices = (p) => restoreChoices(p).filter((c) => !c.main);
const customerParts = {
  files: {
    title: t("files"),
    note: t("website_and_folders"),
    symbol: "folder",
    has: (p) => pointPart(p, "home"),
  },
  email: {
    title: t("email"),
    note: t("messages_in_each_mailbox"),
    symbol: "mail",
    has: (p) => state.MailRecovery && pointPart(p, "mail"),
  },
  databases: {
    title: t("databases_2"),
    note: t("products_orders_and_texts"),
    symbol: "database",
    has: (p) => databaseEngines(p).length > 0,
  },
  other: {
    title: t("other"),
    note: t("settings_and_addresses"),
    symbol: "dns",
    has: (p) => otherChoices(p).length > 0,
  },
};

// A download stays for 30 minutes, everything else can be undone for a day.
const isOver = (j) =>
  !inProgress(j) &&
  Date.now() - Date.parse(j.Finished) >
    (j.State === "Completed" && j.Action.startsWith("download") ? 1800000 : 86400000);
function customerPage() {
  let job = ask.job && state.Jobs?.find((j) => j.ID === ask.job);
  // With a goal the page still has a step to take, whatever the clock here says.
  if (ask.account !== active.Name || (job && !ask.goal && isOver(job))) {
    saveAsk({ account: active.Name });
    job = undefined;
  }
  const points = state.Points || [],
    part = customerParts[ask.part],
    point = points.find((p) => p.ID === ask.point && part?.has(p));
  $("view").append(customerBand());
  const box = div("ask");
  $("view").append(box);
  if (job) followed(box, job);
  else if (!points.length)
    box.append(question(t("nothing_to_go_back_to_yet")), el("p", "muted", t("first_backup_soon")));
  else if (!part) askWhat(box, points);
  else if (!point) askWhen(box, points.filter(part.has));
  else if (ask.part === "other") askOther(box, point);
  else if (ask.part !== "files" && !ask.item) askWhich(box, point);
  else askHow(box, point);
}
function question(text) {
  const title = el("h2", "", text);
  title.tabIndex = -1;
  return title;
}
const backButton = (next) => btn(t("back"), () => answer(next), "link ask-back", "arrow");

function customerBand() {
  const now = safety(),
    last = active.Full || active.Latest;
  if (active.Off && last)
    Object.assign(now, {
      title: t("no_new_backups_now"),
      text: t("the_last_one_is_from", { date: dayName(last.Time) }),
    });
  const tone = active.Off || !last || now.main === "bad" ? " paused" : "";
  return div(
    "safety customer" + tone,
    div(
      "safety-say",
      div("", el("h1", "", el("i", "lamp"), now.title), el("p", "", now.text)),
      ...(now.action ? [now.action] : []),
    ),
  );
}

function askWhat(box, points) {
  const parts = Object.entries(customerParts).filter(([, part]) => points.some(part.has));
  box.append(
    question(t("what_do_you_want_back")),
    div(
      "ask-tiles",
      ...parts.map(([key, part]) => place(part, () => answer({ part: key, point: "", item: null }))),
    ),
  );
  const jobs = state.Jobs || [];
  // A step that led to another one is part of that one.
  const recent = jobs
    .filter(
      (j) =>
        !isBackup(j) &&
        !jobs.some((o) => o.Parent === j.ID) &&
        (inProgress(j) || Date.now() - Date.parse(j.Finished) < 86400000),
    )
    .slice(0, 3);
  const same = points.filter(pointFiles);
  const comparable = same.filter((p) => same.some((o) => o !== p && pointGroup(o) === pointGroup(p)));
  if (recent.length) {
    openStory ??= "";
    box.append(
      div("list-head", el("h2", "", t("recently"))),
      div("panel story-day", ...recent.map((j) => storyRow(jobStory(j)))),
    );
  }
  const links = [
    ...(comparable.length > 1 ? [btn(t("compare_two_backups"), () => compare(comparable), "link")] : []),
    ...(active.PrivacyEnabled ? [btn(t("privacy_and_terms"), viewNotices, "link")] : []),
  ];
  if (links.length) box.append(div("ask-links", ...links));
}

function askWhen(box, points) {
  const list = div("panel ask-list");
  const draw = () => {
    list.replaceChildren(
      ...points.slice(0, allPoints ? undefined : 10).map((p) => {
        const line = btn("", () => answer({ point: p.ID }), "ask-line");
        line.append(el("strong", "", dayName(p.Time)), el("span", "muted", clockOf(p.Time)), icon("arrow"));
        line.title = when(p.Time);
        return line;
      }),
    );
  };
  draw();
  box.append(
    backButton({ part: "" }),
    question(t("from_when")),
    el("p", "muted", t("choose_a_day_before_the_problem")),
    list,
  );
  const rest = points.length - 10;
  if (rest < 1 || allPoints) return;
  const more = btn(
    t("show_older_backups", { count: rest }),
    () => {
      allPoints = true;
      draw();
      more.remove();
      list.children[10].focus({ preventScroll: true });
    },
    "link point-more",
  );
  box.append(more);
}

// Mailboxes and databases inside one backup. Keep them while the page refreshes.
let found = {};
async function readItems(point) {
  if (ask.part === "email")
    return ((await api("mailboxes", { ID: point.ID })).Mailboxes || []).map((address) => {
      const [user, domain] = address.split("@");
      return { title: address, path: "homedir/mail/" + domain + "/" + user };
    });
  const items = [];
  for (const [engine, , replace] of databaseEngines(point))
    for (const n of (await api("databases", { ID: point.ID, Engine: engine })).Entries || [])
      items.push({
        title: n.Name.replace(/\.(?:sql|tar)(?:\.gz)?$/, ""),
        note: bytes(n.Size),
        path: n.Path.slice(1),
        replace,
      });
  return items;
}
function askWhich(box, point) {
  const email = ask.part === "email",
    key = active.Name + ask.part + point.ID,
    list = div("panel ask-list");
  if (found.key !== key) {
    // A running job draws this page every few seconds. Ask only once.
    const next = { key };
    found = next;
    next.reading = readItems(point)
      .then((items) => (next.items = items))
      .catch((error) => {
        if (error.locked || error.privacy) {
          found = {};
          return report(error);
        }
        next.problem = error;
      });
  }
  const draw = () => {
    if (found.problem)
      return list.replaceChildren(
        el("p", "bad", found.problem.message),
        found.problem.signedOut
          ? signIn()
          : btn(
              t("try_again"),
              () => {
                found = {};
                render();
              },
              "link",
            ),
      );
    if (!found.items)
      return list.replaceChildren(...["", "w82", "w64"].map((w) => div("skeleton " + w)));
    if (!found.items.length)
      return list.replaceChildren(el("p", "muted", email ? t("no_mailboxes_here") : t("no_databases_here")));
    list.replaceChildren(
      ...found.items.map((item) => {
        const line = btn("", () => answer({ item }), "ask-line");
        line.append(
          el("strong", "", ...addressParts(item.title)),
          el("span", "muted", item.note || ""),
          icon("arrow"),
        );
        return line;
      }),
    );
  };
  draw();
  box.append(
    backButton({ point: "" }),
    question(email ? t("which_mailbox") : t("which_database")),
    askedFrom(point),
    list,
  );
  found.reading.then(() => list.isConnected && draw());
}
const askedFrom = (point) =>
  el("p", "muted", t("backup_from_day", { day: dayName(point.Time), time: clockOf(point.Time) }));

function askOther(box, point) {
  box.append(
    backButton({ point: "" }),
    question(t("which_setting")),
    askedFrom(point),
    div("ask-tiles", ...otherChoices(point).map((c) => place(c, c.run))),
  );
}

function askHow(box, point) {
  const files = ask.part === "files",
    email = ask.part === "email",
    { path, title, replace } = ask.item || {};
  const data = { ID: point.ID, Path: files ? "homedir" : path };
  // The goal tells the page what follows once the server has prepared it.
  const start = (action, extra = {}, goal = "") => {
    saveAsk({ ...ask, goal });
    return submit(action, { ...data, ...extra });
  };
  const inPlace = files
    ? state.OriginalRestore && (() => start("previewFiles"))
    : email
      ? () => start("prepareMail", {}, "merge")
      : state[replace] && (() => start("restoreDatabase", { PrepareSwap: true }));
  const load = files
    ? () => start("downloadArchive", { Format: "tar.gz", Target: "" }, "fetch")
    : () => start(email ? "download" : "downloadDatabase", {}, "fetch");
  const aside = files
    ? [t("into_a_separate_folder"), () => start("copy")]
    : email
      ? [t("into_a_separate_folder"), () => start("prepareMail", {}, "folder")]
      : [t("into_a_new_database"), () => start("restoreDatabase")];
  box.append(
    backButton(files ? { point: "" } : { item: null }),
    div(
      "panel ask-card",
      question(
        (title || customerParts.files.title) + " · " + dayName(point.Time) + ", " + clockOf(point.Time),
      ),
      div(
        "ask-note",
        icon(inPlace ? "history" : "down"),
        el(
          "span",
          "",
          !inPlace
            ? t("nothing_changes_on_your_site")
            : files
              ? t("you_decide_before_anything_changes")
              : email
                ? t("only_missing_messages_return")
                : t("current_data_is_kept"),
        ),
      ),
      div(
        "actions",
        ...(inPlace ? [btn(t("restore_in_place"), inPlace, "primary", "history")] : []),
        btn(t("download"), load, inPlace ? "" : "primary", "down"),
        btn(aside[0], aside[1], "link"),
      ),
      ...(files
        ? [
            el(
              "p",
              "ask-single",
              t("only_need_one_file") + " ",
              btn(t("choose_it"), () => browse(point, "homedir"), "link"),
            ),
          ]
        : []),
      ...(email
        ? [
            el(
              "p",
              "ask-single",
              t("only_need_one_message") + " ",
              btn(t("choose_it"), () => start("prepareMail", {}, "pick"), "link"),
            ),
          ]
        : []),
    ),
  );
}

// After a request the page follows its job to the end.
function follow(reply, action) {
  const job = reply.State?.Jobs?.find((j) => j.Action === action);
  saveAsk({ ...ask, account: active.Name, job: isBackup({ Action: action }) ? "" : job?.ID || ask.job });
  return load(active.Name, "history").then(() => $("view").querySelector(".ask h2")?.focus());
}
const undoButtons = (j) => jobTools(j).filter((b) => !b.classList.contains("primary"));
function followed(box, job) {
  const over = () => answer({ part: "", point: "", item: null, job: "", goal: "" });
  const card = (symbol, tone, title, ...items) => {
    // Screen readers hear about every new step, wherever the keyboard is.
    if ($("spoken").textContent !== title) $("spoken").textContent = title;
    box.append(
      div(
        "panel ask-card",
        div("ask-result", el("span", "badge " + tone, icon(symbol)), question(title)),
        ...items,
      ),
    );
  };
  const end = (label = t("done")) => btn(label, over);
  if (inProgress(job)) {
    card(
      "clock",
      "",
      runningTexts[job.Action] || jobTitle(job),
      el("p", "muted", moreToCome(job) ? t("keep_this_page_open") : t("you_can_close_this_page")),
      div("band-pulse"),
      ...(job.CanCancel
        ? [
            div(
              "actions",
              btn(t("cancel"), () => confirmTask("cancel", { ID: job.ID })),
            ),
          ]
        : []),
    );
    return;
  }
  if (job.State !== "Completed" && !(job.State === "Partial" && !needsAttention(job))) {
    card(
      "problem",
      "fail",
      storyTitle(job),
      ...problemBox(job),
      ...jobNotes(job),
      div("actions", ...jobTools(job), end(t("start_again"))),
    );
    return;
  }
  if (job.Action === "previewFiles" && job.CanReview) return filesReady(card, job, end);
  if (job.CanRestoreMail && ["merge", "folder"].includes(ask.goal)) {
    card(
      "clock",
      "",
      runningTexts.restoreMail,
      el("p", "muted", t("keep_this_page_open")),
      div("band-pulse"),
    );
    restoreMailbox(job).catch(report);
    return;
  }
  if (job.Action === "prepareMail" && !job.CanRestoreMail)
    return card(
      "mail",
      "",
      job.Messages ? t("messages_are_not_ready_any_more") : t("this_mailbox_was_empty"),
      el("p", "muted", job.Messages ? t("they_stay_ready_for_30_minutes") : t("choose_another_day")),
      div("actions", end(t("start_again"))),
    );
  if (job.CanFetch && ask.goal === "fetch") {
    saveAsk({ ...ask, goal: "" });
    download(job.ID);
  }
  const kind = job.PrepareSwap ? "swap" : job.Action;
  const [title, note] = finishedTexts[
    switchesLive(job) && finishedTexts[kind + "Live"] ? kind + "Live" : kind
  ] || [storyTitle(job)];
  if (job.CanRestoreMail && ask.goal === "pick") {
    saveAsk({ ...ask, goal: "" });
    mailReview(job).catch(report);
  }
  const ready = jobTools(job).filter((b) => b.classList.contains("primary"));
  card(
    "check",
    "good",
    title,
    ...(job.Problem ? problemBox(job) : note ? [el("p", "muted", note)] : jobNotes(job)),
    ...(job.State === "Partial" ? [el("p", "muted", t("links_were_skipped"))] : []),
    ...(job.Action === "copy" || job.Action === "restoreDatabase" || job.Action === "restoreMail"
      ? [el("code", "ask-place", job.Action === "copy" ? "~/" + job.Result : job.Target || job.Result)]
      : []),
    div("actions", ...ready, end(), ...undoButtons(job)),
  );
}
function moreToCome(job) {
  return (
    ["previewFiles", "prepareMail"].includes(job.Action) ||
    job.PrepareSwap ||
    ["download", "downloadArchive", "downloadDatabase"].includes(job.Action)
  );
}

// Nothing on the site has changed yet. One more question decides how much.
function filesReady(card, job, end) {
  const { Create, Folders, Replace } = job.Totals,
    missing = Create + Folders;
  const apply = (Overwrite) => submit("applyFiles", { ID: job.ID, Overwrite });
  const list = btn(t("see_the_list"), () => fileReview(job), "link");
  if (!missing && !Replace)
    return card("check", "good", t("files_are_already_the_same"), div("actions", end()));
  card(
    "folder",
    "",
    Replace ? t("replace_changed_files_too") : t("bring_the_missing_files_back"),
    el("p", "", t("files_found", { missing, changed: Replace })),
    el("p", "muted", t("replaced_files_are_kept")),
    div(
      "actions",
      ...(missing ? [btn(t("only_the_missing"), () => apply(false), Replace ? "" : "primary")] : []),
      ...(Replace
        ? [btn(missing ? t("missing_and_changed") : t("replace_them"), () => apply(true), "primary")]
        : []),
      list,
      end(t("cancel")),
    ),
  );
}
async function restoreMailbox(job) {
  const merge = ask.goal === "merge",
    [domain, user] = job.Path.slice("homedir/mail/".length).split("/"),
    address = user + "@" + domain;
  // Once only, also when the page refreshes in between.
  saveAsk({ ...ask, goal: "" });
  try {
    const { Mail } = await api("mailReview", { ID: job.ID });
    if (Mail.Targets?.includes(address))
      return await submit("restoreMail", { ID: job.ID, Target: address, Folder: "", Merge: merge });
  } finally {
    // Nothing is on its way after a refusal, or while conditions wait for an
    // answer. The page then offers the messages instead.
    if (active && ask.job === job.ID) render();
  }
  // The mailbox is gone. Let the customer pick another one.
  return mailReview(job);
}

const runningTexts = {
  previewFiles: t("comparing_your_files"),
  applyFiles: t("your_files_are_coming_back"),
  copy: t("your_files_are_being_copied"),
  prepareMail: t("reading_your_messages"),
  restoreMail: t("your_messages_are_coming_back"),
  restoreDatabase: t("preparing_your_database"),
  restoreDatabaseInPlace: t("your_database_is_coming_back"),
  download: t("preparing_your_download"),
  downloadArchive: t("preparing_your_download"),
  downloadDatabase: t("preparing_your_download"),
};
const downloadReady = [t("your_download_is_ready"), t("it_starts_on_its_own")];
const finishedTexts = {
  applyFiles: [t("your_files_are_back"), t("check_your_site_undo_files")],
  copy: [t("your_files_are_in_a_new_folder"), t("find_them_in_the_file_manager")],
  restoreMail: [t("your_messages_are_back"), t("open_your_mail_to_see_them")],
  prepareMail: [t("your_messages_are_ready"), t("choose_what_you_want_back")],
  swap: [t("your_database_is_ready"), t("compare_it_before_it_replaces")],
  swapLive: [t("your_database_is_ready"), t("see_what_changes_first")],
  restoreDatabase: [t("your_database_is_in_a_new_one"), t("find_it_in_databases")],
  restoreDatabaseInPlace: [t("your_database_is_back"), t("check_your_site_undo_until_written")],
  restoreDatabaseInPlaceLive: [t("your_database_is_back"), t("check_your_site_undo_possible")],
  download: downloadReady,
  downloadArchive: downloadReady,
  downloadDatabase: downloadReady,
};

// Someone without backups who opens an old link.
function nothingHere() {
  $("nav").replaceChildren();
  $("view").setAttribute("aria-busy", "false");
  $("view").replaceChildren(
    div(
      "empty never",
      el("span", "badge", icon("history")),
      el("h1", "", t("no_backups_here")),
      el("p", "", t("ask_your_host")),
    ),
  );
}

// Three usual choices in WHM. The separate permissions stay below them.
function customerLevels({ restore, extra, rest }) {
  const all = [...restore, ...extra, ...rest];
  const levels = [
    { title: t("look_and_download"), note: t("look_and_download_note"), symbol: "down", on: [] },
    { title: t("also_restore"), note: t("also_restore_note"), symbol: "history", on: restore },
    {
      title: t("also_back_up"),
      note: t("also_back_up_note"),
      symbol: "shield",
      on: [...restore, ...extra],
    },
  ];
  const own = el("p", "muted", t("own_mix_of_permissions"));
  own.setAttribute("role", "status");
  const element = div("ways");
  element.setAttribute("role", "radiogroup");
  element.setAttribute("aria-label", t("what_the_customer_can_do"));
  for (const level of levels) {
    level.box = el("input", "");
    level.box.type = "radio";
    level.box.name = "customerLevel";
    level.box.onchange = () => {
      // Twice, because some permissions unlock others.
      for (let i = 0; i < 2; i++)
        for (const box of all) {
          box.checked = level.on.includes(box);
          box.onchange?.();
        }
      sync();
    };
    element.append(
      el(
        "label",
        "way",
        level.box,
        icon(level.symbol),
        div("", el("strong", "", level.title), el("small", "", level.note)),
      ),
    );
  }
  function sync() {
    for (const level of levels)
      level.box.checked = all.every((box) => box.checked === level.on.includes(box));
    own.hidden = levels.some((level) => level.box.checked);
  }
  sync();
  return { items: [element, own], sync };
}
