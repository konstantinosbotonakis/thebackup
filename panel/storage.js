const storageModes = { active: t("active"), readonly: t("read_only"), disabled: t("disabled") };

function storageLabel(p) {
  return p.Name + " · " + p.Type.toUpperCase();
}
function storageName(value = "") {
  const box = el("input", "");
  box.required = true;
  box.maxLength = 16;
  box.pattern = "[a-z][a-z0-9]{0,15}";
  box.title = t("start_with_a_lowercase_letter_use");
  box.value = value;
  box.autocomplete = "off";
  return box;
}

async function refreshStorage(message) {
  $("dialog").close();
  await load(active?.Name, "storage");
  notice(message);
}

function editStorage(profiles, current) {
  const roots = profiles.filter((p) => !p.Root && p.Available);
  if (!current && !roots.length) {
    addLocation();
    return;
  }
  const name = storageName(current?.Name);
  const parent = el("select", "");
  for (const p of roots) parent.append(new Option(storageLabel(p), p.Name));
  const mode = groupSelect(storageModes, current?.Mode || "active");
  const limit = queueNumber(current?.DiskLimit || 0, 0, 100);
  const budget = queueNumber(current?.BudgetMiB || 0, 0, 2 ** 32);
  const lock = queueNumber(current?.LockDays || 0, current?.LockDays || 0, 36500);
  const ack = el("input", "");
  ack.type = "checkbox";
  const consent = el("label", "lock-consent", ack, t("i_understand_this_period_cannot_be"));
  const note = el("small", "muted");
  const lockBlock = div("storage-lock", el("label", "", t("object_lock_minimum_days"), lock), note, consent);
  function updateLock() {
    ack.checked = false;
    consent.hidden = !(lock.valueAsNumber > (current?.LockDays || 0));
    note.textContent = lock.valueAsNumber
      ? t("requires_versioning_a_default_compliance_rule")
      : t("zero_leaves_protection_to_the_parent");
  }
  lock.oninput = updateLock;
  name.oninput = updateLock;
  const connections = queueNumber(current?.Connections || 0, 0, 64);
  const cap = div(
    "storage-cap",
    el("label", "", t("stop_new_backups_at_disk_usage"), limit),
    el("small", "muted", t("zero_disables_this_limit_new_writes")),
  );
  const objectCap = div(
    "storage-cap",
    el("label", "", t("budget_per_s3_repository_mib"), budget),
    el("small", "muted", t("zero_disables_the_budget_thebackup_lists")),
  );
  const inherited = el("small", "muted");
  const root = () => current || roots[parent.selectedIndex];
  const message = el("p", "");
  function update() {
    cap.hidden = !["local", "sftp"].includes(root().Type);
    objectCap.hidden = lockBlock.hidden = root().Type !== "s3";
    updateLock();
    const higher = current ? profiles.find((p) => p.Name === current.Root) : root();
    const higherLimit = higher?.Limits;
    inherited.textContent = higherLimit?.BudgetMiB
      ? t("the_parent_budget_of_per_repository", { bytes: bytes(higherLimit.BudgetMiB * 2 ** 20) })
      : higherLimit?.DiskLimit
        ? t("the_parent_stops_writes_at_usage", { diskLimit: higherLimit.DiskLimit })
        : "";
    if (higherLimit?.LockDays)
      inherited.textContent +=
        " " + t("the_parent_requires_at_least_days", { lockDays: higherLimit.LockDays });
    inherited.hidden = !inherited.textContent;
    message.textContent =
      mode.value === "disabled"
        ? t("all_reads_and_writes_to_this")
        : mode.value === "readonly"
          ? t("allow_inspection_downloads_and_recovery_new")
          : t("allow_backups_recovery_and_configured_retention");
  }
  parent.onchange = mode.onchange = update;
  update();
  const warning = el("p", "bad");
  warning.setAttribute("role", "alert");
  async function save() {
    if (
      !name.reportValidity() ||
      !connections.reportValidity() ||
      (!cap.hidden && !limit.reportValidity()) ||
      (!objectCap.hidden && (!budget.reportValidity() || !lock.reportValidity()))
    )
      return;
    if (!current && profiles.some((p) => p.Name === name.value)) {
      warning.textContent = t("this_name_is_already_in_use");
      name.focus();
      return;
    }
    if (!lockBlock.hidden && !consent.hidden && !ack.checked) {
      warning.textContent = t("confirm_the_retention_period_and_potential");
      ack.focus();
      return;
    }
    const Profile = {
      Name: name.value,
      Root: current ? current.Root : parent.value,
      Mode: mode.value,
      DiskLimit: cap.hidden ? 0 : limit.valueAsNumber,
      BudgetMiB: objectCap.hidden ? 0 : budget.valueAsNumber,
      LockDays: lockBlock.hidden ? 0 : lock.valueAsNumber,
      Connections: connections.valueAsNumber,
    };
    try {
      const Confirmation = Profile.LockDays ? "LOCK " + Profile.Name + " " + Profile.LockDays : "";
      await api("saveStorage", { Profile, Approval: root().Version, Confirmation });
    } catch (error) {
      warning.textContent = error.message;
      return;
    }
    await refreshStorage(t("destination_saved_refresh_the_recovery_vault"));
  }
  modal(
    "storage",
    current
      ? t("limits_for", { name: current.Name === "local" ? storageKind("local") : current.Name })
      : t("new_subfolder"),
    el(
      "p",
      "",
      current
        ? t("changes_apply_to_this_destination_and") + " · " + current.Accounts + "."
        : t("choose_a_server_location_thebackup_will"),
    ),
    div(
      "storage-form",
      ...(current ? [] : [el("label", "", t("name"), name), el("label", "", t("server_location"), parent)]),
      el("label", "", t("access"), mode),
      message,
      cap,
      objectCap,
      lockBlock,
      inherited,
      el("label", "", t("connections_per_operation"), connections),
      el("small", "muted", t("use_1_64_connections_or_zero")),
      warning,
    ),
    div(
      "actions",
      btn(t("cancel"), () => $("dialog").close()),
      btn(t("save_destination"), save, "primary"),
    ),
  );
}

function removeStorage(p) {
  modal(
    "bin",
    t("remove", { name: p.Name }),
    el("p", "", t("this_removes_an_unused_profile_stored")),
    div(
      "actions",
      btn(t("cancel"), () => $("dialog").close()),
      btn(
        t("remove_profile"),
        async () => {
          await api("removeStorage", { Profile: { Name: p.Name }, Approval: p.Version });
          await refreshStorage(t("destination_profile_removed"));
        },
        "bad",
      ),
    ),
  );
}

function storageCapacity(p) {
  const box = div("storage-usage");
  const report = div("");
  report.setAttribute("role", "status");
  const object = p.Type === "s3",
    repo = !!p.Account;
  const label = repo ? t("on", { label: p.Label || t("primary"), account: p.Account }) : p.Name;
  const { DiskLimit: limit, BudgetMiB } = p.Limits;
  const budget = BudgetMiB * 2 ** 20;
  const policy = object
    ? budget
      ? t("budget_per_repository", { bytes: bytes(budget) })
      : t("no_repository_budget")
    : limit
      ? t("stop_writes_at_used", { limit })
      : t("no_disk_limit");
  const tip = (text, css = "muted") => el("small", css, text);
  if (p.Changed || p.Limits.Disabled || p.Held)
    return tip(p.Changed ? t("review_the_location") : p.Held ? t("on_recovery_hold") : t("checks_disabled"));
  if (!["local", "sftp", "s3"].includes(p.Type)) return tip(t("check_capacity_with_your_provider"));
  if (object && !repo) return tip(policy);

  function show(usage) {
    const { Total, Available, Used, Objects, Checked, Parent, AtLimit } = usage;
    const size = object ? budget : Total;
    const used = object ? Used : Total - Available;
    const percent = size ? (used / size) * 100 : 0;
    const full = AtLimit ?? (limit > 0 && percent >= limit);
    const description = object
      ? (budget ? t("of", { bytes: bytes(used), bytes2: bytes(budget) }) : bytes(used) + "") +
        " · " +
        (Objects === 1
          ? t("object", { objects: Objects.toLocaleString(locale) })
          : t("objects", { objects: Objects.toLocaleString(locale) }))
      : t("used", { count: Math.floor(percent) }) +
        " · " +
        t("free", { bytes: bytes(Available) }) +
        (limit ? " · " + t("limit", { limit }) : "");
    report.replaceChildren();
    if (size) {
      const bar = el("progress", full ? "at-limit" : "");
      bar.max = 100;
      bar.value = Math.min(percent, 100);
      bar.setAttribute(
        "aria-label",
        object ? t("repository_budget", { label }) : t("volume_used", { label }),
      );
      bar.setAttribute("aria-valuetext", description);
      report.append(bar);
    }
    report.append(tip(description, full ? "bad" : "muted"));
    if (full) report.append(tip(t("limit_reached_new_backups_and_copies"), "bad"));
    if (Parent) report.append(tip(t("parent_volume") + " · " + t("folder_not_created_yet")));
    if (Checked) report.append(tip(t("checked", { date: when(Checked) })));
  }
  box.append(report);
  if (p.Usage) show(p.Usage);
  else report.append(tip(p.Type === "local" ? t("capacity_unavailable") : policy));
  if (p.Type !== "local") {
    const action = object ? t("measure_usage") : t("check_capacity");
    const button = btn(
      action,
      async () => {
        report.replaceChildren(tip(object ? t("counting_current_objects") : t("checking_free_space")));
        report.setAttribute("aria-busy", "true");
        try {
          const selection = repo ? { Target: p.Label } : { Destination: p.Name };
          const { Capacity } = await api(
            "storageCapacity",
            { ...selection, Approval: p.Version },
            p.Account || "",
          );
          if (box.isConnected) show(Capacity);
        } catch (error) {
          if (box.isConnected) report.replaceChildren(tip(policy), tip(error.message, "bad"));
        } finally {
          report.setAttribute("aria-busy", "false");
        }
      },
      "link",
    );
    button.setAttribute("aria-label", action + " · " + label);
    box.append(button);
  }
  return box;
}

async function browseCopy(repository) {
  const seq = ++browseID;
  const title = t("secondary_2") + " · " + repository.Label;
  modal("storage", title, el("p", "", t("checking_the_repository_and_loading_its")));
  const { CopyPoints = [] } = await api("copyPoints", { Target: repository.Label }, repository.Account);
  if (seq !== browseID || !$("dialog").open || active?.Name !== repository.Account) return;
  if (!CopyPoints.length) {
    modal("storage", title, el("p", "", t("there_are_no_recovery_points_here")));
    return;
  }
  const points = el("select", "");
  for (const p of CopyPoints) points.append(new Option(when(p.Time) + " · " + p.ID.slice(0, 8), p.ID));
  const detail = el("p", "");
  detail.setAttribute("role", "status");
  points.onchange = () => {
    const p = CopyPoints[points.selectedIndex];
    detail.textContent = pointLabel(p) + " · " + bytes(p.Bytes);
  };
  points.onchange();
  modal(
    "storage",
    title,
    el("p", "", repository.Account + " · " + t("download_from_this_copy_even_when")),
    div("storage-form", el("label", "", t("recovery_point"), points), detail),
    div(
      "actions",
      btn(t("cancel"), () => $("dialog").close()),
      btn(
        t("choose_archive"),
        () => archiveDownload(CopyPoints[points.selectedIndex], repository.Label),
        "primary",
        "down",
      ),
    ),
  );
}

async function protectedHistory(repo) {
  const request = (ID = "") =>
    api("lockedSets", { Target: repo.Label, Approval: repo.Version, ID }, repo.Account);
  const title = t("protected_recovery_sets");
  const seq = ++browseID;
  const current = () => seq === browseID && $("dialog").open && active?.Name === repo.Account;
  modal("storage", title, el("p", "", t("checking_s3_retention_and_looking_for")));
  const {
    Protected: { Default: rule, Sets = [] },
  } = await request();
  if (!current()) return;
  const policy = rule
    ? t("compliance") +
      " · " +
      (rule.Days
        ? rule.Days === 1
          ? t("bucket_default_day", { days: rule.Days })
          : t("bucket_default_days", { days: rule.Days })
        : rule.Years === 1
          ? t("bucket_default_year", { years: rule.Years })
          : t("bucket_default_years", { years: rule.Years }))
    : t("bucket_compliance_unverified_check_s3_defaults");
  const context = () =>
    el("p", "lock-private modal-note", repo.Account + " · " + (repo.Label || t("primary_2")) + " · S3");
  const sets = el("select", "");
  for (const set of Sets) sets.append(new Option(when(set.Created) + " · " + set.ID.slice(0, 8), set.ID));
  function list() {
    const feedback = el("p", "muted");
    feedback.setAttribute("role", "status");
    const verify = btn(
      t("verify_set"),
      async () => {
        const id = sets.value;
        feedback.textContent = t("reading_the_protected_index");
        sets.disabled = true;
        try {
          const {
            Protected: { Set },
          } = await request(id);
          if (!current()) return;
          show(Set, id);
        } catch (error) {
          if (error.locked || error.privacy) throw error;
          if (current()) {
            feedback.className = "bad";
            feedback.textContent = t("try_an_earlier_set_or_refresh", { message: error.message });
          }
        } finally {
          sets.disabled = false;
        }
      },
      "primary",
      "lock",
    );
    modal(
      "storage",
      title,
      context(),
      el("p", rule ? "ok" : "bad", policy),
      ...(rule && !rule.LifecycleChecked ? [el("p", "muted", t("this_provider_has_no_lifecycle_api"))] : []),
      ...(Sets.length
        ? [
            el("p", "", t("each_set_records_the_exact_s3")),
            div("storage-form", el("label", "", t("set_created"), sets)),
            feedback,
            div(
              "actions",
              btn(t("close"), () => $("dialog").close()),
              verify,
            ),
          ]
        : [el("p", "", t("no_recovery_sets_found_run_a"))]),
    );
  }
  function show(set, id) {
    const points = el("select", "");
    for (const point of set.Points)
      points.append(new Option(when(point.Time) + " · " + point.ID.slice(0, 8), point.ID));
    const selected = () => set.Points[points.selectedIndex];
    const detail = el("p", "lock-private");
    detail.setAttribute("role", "status");
    points.onchange = () => {
      detail.textContent = pointLabel(selected()) + " · " + bytes(selected().Bytes);
    };
    points.onchange();
    const expired = Date.parse(set.Until) <= Date.now();
    modal(
      "check",
      t("verified_recovery_index"),
      context(),
      div(
        "lock-facts",
        div("", el("small", "", t("set_created")), el("strong", "", when(set.Created))),
        div(
          "",
          el("small", "", expired ? t("retention_window_ended") : t("minimum_protection_until")),
          el("strong", expired ? "bad" : "ok", when(set.Until)),
        ),
        div("", el("small", "", t("encrypted_staging_data")), el("strong", "", bytes(set.Bytes))),
        div("", el("small", "", t("object_versions")), el("strong", "", set.Objects.toLocaleString(locale))),
      ),
      ...(expired ? [el("p", "bad", t("versions_may_have_expired_recovery_requires"))] : []),
      div("storage-form", el("label", "", t("recovery_point"), points), detail),
      el("p", "", t("thebackup_downloads_this_set_to_private")),
      div(
        "actions",
        btn(t("back_to_sets"), list),
        btn(
          t("choose_archive"),
          () => archiveDownload(selected(), repo.Label, { LockSet: id, Approval: repo.Version }),
          "primary",
          "down",
        ),
      ),
    );
  }
  list();
}

async function storageView() {
  const box = div("storage-view", el("p", "muted", t("reading_storage_settings")));
  $("view").append(box);
  const { Storage } = await api("storage");
  if (!box.isConnected) return;
  const profiles = Storage.Profiles || [];
  const stores = (Storage.Repositories || []).filter((r) => r.Account === active?.Name);
  box.replaceChildren(
    ...(active && stores.length ? storageMap(stores, profiles) : []),
    ...storagePlaces(profiles),
  );
}

// Where this account goes: one line to each place, with the chosen one open.
let chosenStore = "";
function storageMap(stores, profiles) {
  const copies = state.Protection?.Copies || [];
  const symbols = { local: "server", s3: "bucket" };
  const places = stores.map((r) => {
    const copy = r.Label && copies.find((c) => c.Label === r.Label);
    const time = r.Label ? copy?.Time : state.Points?.[0]?.Time;
    const profile = profiles.find((p) => p.Name === r.Destination);
    const usage = r.Type !== "s3" && (r.Usage || profile?.Usage);
    const [tone, status] = r.Held
      ? ["bad", t("on_recovery_hold")]
      : r.Limits.Disabled
        ? ["bad", t("disabled")]
        : copy?.Behind
          ? ["warn", time ? t("place_behind") : t("place_empty")]
          : ["ok", t("place_works")];
    return {
      r,
      profile,
      tone,
      status,
      title: r.Label ? t("copy") + " · " + r.Label : t("main_backup"),
      note: [storageKind(r.Type), time ? shortTime(time) : t("empty")].join(", "),
      used: usage?.Total && ((usage.Total - usage.Available) / usage.Total) * 100,
      free: usage?.Total && usage.Available,
      points: r.Label ? "" : state.Points?.length,
    };
  });
  const offsite = stores.some((r) => r.Type !== "local"),
    behind = places.some((p) => p.tone === "warn");
  const spots = div("spots"),
    sheet = div("panel place-sheet");
  const draw = () => {
    const chosen = places.find((p) => p.r.Label === chosenStore) || places[0];
    spots.replaceChildren(
      ...places.map((p) => {
        const spot = el(
          "button",
          "spot",
          icon(symbols[p.r.Type] || "box"),
          div("", el("strong", "", p.title), el("small", "", p.note)),
        );
        const end = div("spot-end");
        if (Number.isFinite(p.used)) {
          const bar = el("progress", "");
          bar.max = 100;
          bar.value = p.used;
          bar.setAttribute("aria-label", t("volume_used", { label: p.title }));
          end.append(bar);
        }
        if (p.tone !== "ok") end.append(icon("problem"));
        spot.append(end);
        spot.type = "button";
        spot.setAttribute("aria-pressed", p === chosen);
        spot.onclick = () => {
          chosenStore = p.r.Label;
          draw();
          spots.children[places.indexOf(p)].focus({ preventScroll: true });
        };
        return spot;
      }),
      ...(active.Held
        ? []
        : [btn(t("add_a_second_copy_2"), () => addLocation({ copy: true }), "spot add", "plus")]),
    );
    sheet.replaceChildren(...placeSheet(chosen, profiles));
  };
  draw();
  const advice = behind
    ? t("places_behind")
    : !offsite
      ? t("every_backup_is_on_this_server")
      : stores.length > 1
        ? t("places_safe")
        : t("places_one_away");
  const map = div(
    "place-map",
    div(
      "link-node",
      icon("site"),
      div(
        "",
        el("strong", "", active.Name),
        el("small", "", active.Directory ? t("server_folder") : t("live_account")),
      ),
    ),
    div("fork"),
    spots,
  );
  return [
    band(
      stores.length === 1
        ? t("kept_in_one_place", { name: active.Name })
        : t("kept_in_places", { name: active.Name, count: stores.length }),
      advice,
      behind && btn(t("update_the_copies"), () => confirmTask("sync")),
      map,
    ),
    sheet,
  ];
}
// The choice beside every new place for backups. Off unless someone ticks it.
function encryptionChoice() {
  const box = el("input", "");
  box.type = "checkbox";
  const label = el(
    "label",
    "encryption-choice",
    box,
    div("", el("strong", "", t("encrypt_these_backups")), el("small", "", t("encryption_explained"))),
  );
  return { box, label };
}
function editEncryption(r) {
  const encrypt = r.Open;
  modal(
    encrypt ? "lock" : "problem",
    encrypt ? t("encrypt_backups_now") : t("remove_encryption_now"),
    el("p", "modal-note", r.Account + " · " + (r.Label || t("primary"))),
    el("p", "", encrypt ? t("only_this_server_opens_them") : t("anyone_with_the_files_opens_them")),
    el("p", "", encrypt ? t("earlier_readers_can_keep_access") : t("nothing_is_copied_again")),
    div(
      "actions",
      btn(t("cancel"), () => $("dialog").close()),
      btn(
        encrypt ? t("encrypt") : t("remove_encryption"),
        async () => {
          await api("encryptStorage", { Target: r.Label, Encrypted: encrypt }, r.Account);
          $("dialog").close();
          await load();
          notice(encrypt ? t("backups_are_encrypted") : t("backups_open_without_a_key"));
        },
        "primary",
      ),
    ),
  );
}
function placeSheet({ r, profile, tone, status, title, free, points }, profiles) {
  const facts = div("facts");
  const show = (...items) =>
    facts.replaceChildren(
      ...items
        .filter(([value]) => value || value === 0)
        .map(([value, label]) => div("", el("strong", "", value), el("small", "", label))),
    );
  const known = [
    [free ? bytes(free) : "", t("fact_free")],
    [points ? points.toLocaleString(locale) : "", t("recovery_points_2")],
    [profile?.Accounts ? profile.Accounts.toLocaleString(locale) : "", t("fact_accounts")],
    [r.Open ? t("encryption_off") : t("encryption_on"), t("encryption")],
  ];
  show(...known);
  const result = el(
    "p",
    "muted",
    r.Pinned || r.Held ? "" : t("older_repository") + " · " + t("identity_not_recorded"),
  );
  result.setAttribute("role", "status");
  const check = btn(
    t("check_storage"),
    async () => {
      result.className = "muted";
      result.textContent = t("checking_credentials_and_reading_repository_data");
      try {
        const { StorageCheck: c } = await api("checkStorage", { Target: r.Label }, r.Account);
        result.className = c.Pinned ? "ok" : "muted";
        result.textContent = c.Pinned
          ? t("identity_verified")
          : t("connected") + " · " + t("identity_not_recorded");
        show(
          known[0],
          [c.Points.toLocaleString(locale), t("recovery_points_2")],
          [bytes(c.Referenced), t("fact_stored")],
          [c.Points ? when(c.Latest) : "", t("fact_latest")],
          known[3],
        );
      } catch (error) {
        result.className = "why";
        result.textContent = error.message;
      }
    },
    "",
    "shield",
  );
  check.setAttribute(
    "aria-label",
    t("check_storage_for_on", { label: r.Label || t("primary"), account: r.Account }),
  );
  const usable = !r.Held && !r.Limits.Disabled;
  check.disabled = !usable;
  return [
    div("list-head", el("h2", "", title), el("span", "tag " + tone, status)),
    facts,
    el("code", "address", r.Address),
    ...(r.Limits.LockDays
      ? [
          el(
            "p",
            "lock-requirement",
            t("object_lock_required") + " · " + t("days", { lockDays: r.Limits.LockDays }),
          ),
        ]
      : []),
    ...(!r.Held && ["sftp", "s3"].includes(r.Type) ? [storageCapacity(r)] : []),
    result,
    div(
      "actions",
      check,
      ...(r.Label && usable ? [btn(t("recovery_points_2"), () => browseCopy(r), "", "history")] : []),
      ...(r.Type === "s3" && r.Pinned && usable && r.Limits.LockDays
        ? [btn(t("protected_sets"), () => protectedHistory(r), "", "lock")]
        : []),
      ...(usable && !r.Limits.ReadOnly
        ? [btn(r.Open ? t("encrypt") : t("remove_encryption"), () => editEncryption(r), "", "lock")]
        : []),
      ...(profile && !profile.Changed ? [btn(t("place_limits"), () => editStorage(profiles, profile))] : []),
    ),
  ];
}

// Every place on this server, for all accounts.
function storagePlaces(profiles) {
  const rows = div("panel");
  for (const p of profiles) {
    const status = p.Changed
      ? t("location_changed")
      : !p.Available && p.Mode === "active"
        ? t("parent_restricted")
        : storageModes[p.Mode];
    const stats = [
      p.Name === "local" ? "" : storageKind(p.Type),
      p.Root ? t("under", { root: p.Root }) : "",
      p.Accounts === 1
        ? t("used_by_backup", { accounts: p.Accounts })
        : t("used_by_backups", { accounts: p.Accounts }),
      p.Groups ? t("shared_jobs", { groups: p.Groups }) : "",
      p.Limits.LockDays ? t("object_lock") + " · " + t("days", { lockDays: p.Limits.LockDays }) : "",
      p.Limits.Connections
        ? p.Limits.Connections === 1
          ? t("connection", { connections: p.Limits.Connections })
          : t("connections", { connections: p.Limits.Connections })
        : "",
    ]
      .filter(Boolean)
      .join(" · ");
    const actions = div("actions");
    if (!p.Changed) {
      const edit = btn(t("place_limits"), () => editStorage(profiles, p));
      edit.setAttribute("aria-label", t("edit_destination", { name: p.Name }));
      const unused = !p.Accounts && !p.Groups && !p.LockDays;
      actions.append(
        edit,
        ...moreMenu(
          ...(p.Type === "s3" && !p.Root ? [btn(t("update_keys"), () => addLocation({ current: p }))] : []),
          ...(unused && p.Root ? [btn(t("remove_2"), () => removeStorage(p), "bad")] : []),
          ...(unused && !p.Root && p.Name !== "local"
            ? [btn(t("remove_2"), () => removeLocation(p), "bad")]
            : []),
        ),
      );
    }
    rows.append(
      div(
        "row storage-row",
        el("span", "badge", icon({ local: "server", s3: "bucket" }[p.Type] || "box")),
        div(
          "grow",
          el("strong", "", p.Name === "local" ? storageKind("local") : p.Name),
          el("small", "", stats),
          el("code", "address", p.Address),
        ),
        storageCapacity(p),
        el("span", "tag " + (p.Available ? "ok" : "bad"), status),
        actions,
      ),
    );
  }
  return [
    div(
      "list-head",
      el("h2", "", t("all_places")),
      div(
        "actions",
        btn(t("add_save_location"), () => addLocation(), "", "plus"),
        ...moreMenu(
          btn(t("refresh"), () => load()),
          btn(t("bring_accounts_back"), () => addLocation({ find: true })),
          btn(t("new_subfolder"), () => editStorage(profiles)),
          ...(!active ? [btn(t("enrol_account"), enrol)] : []),
        ),
      ),
    ),
    rows,
    div(
      "panel more-settings place-help",
      el(
        "details",
        "",
        el("summary", "", el("strong", "", t("places_help")), el("small", "", t("places_help_note"))),
        el("p", "", t("local_and_sftp_capacity_refers_to")),
        el("p", "", t("check_storage_reads_the_catalogue_and")),
        el("p", "", t("measure_usage_lists_current_s3_objects")),
      ),
    ),
  ];
}
