const storageKinds = {
  local: t("this_server"),
  sftp: "SFTP",
  s3: "S3",
  b2: "Backblaze B2",
  azure: "Azure",
  gs: "Google Cloud",
};

function storageKind(type = "") {
  return storageKinds[type.toLowerCase()] || type;
}
function field(value = "", type = "text") {
  const box = el("input", "");
  box.type = type;
  box.value = value;
  box.required = true;
  box.autocomplete = type === "password" ? "new-password" : "off";
  box.spellcheck = false;
  // These belong to a storage server. Keep password managers from offering to
  // save them as the login for this panel.
  if (type === "password")
    for (const mark of ["1pIgnore", "lpignore", "bwignore"]) box.dataset[mark] = "true";
  return box;
}

// A picture of two ends and the line between them. It repeats what the text
// says, so screen readers skip it.
function linkPicture(from, to, badge) {
  const node = (n) =>
    div(
      "link-node" + (n.ghost ? " ghost" : ""),
      icon(n.symbol),
      div("", el("strong", "", n.title), el("small", "", ...addressParts(n.note))),
    );
  const mark = el("span", "link-badge", icon(badge));
  const wire = div("link-wire", ...[1, 2, 3].map(() => el("span", "link-dot")), mark);
  const ends = [node(from), node(to)];
  const swap = (i, n) => {
    const next = node(n);
    ends[i].replaceWith(next);
    ends[i] = next;
  };
  const element = div("link-stage", div("link-map", ends[0], wire, ends[1]));
  element.setAttribute("aria-hidden", "true");
  return {
    element,
    from: (n) => swap(0, n),
    to(n) {
      swap(1, n);
      element.classList.toggle("same", !!n.same);
    },
    mark(name) {
      badge = name;
      mark.replaceChildren(icon(name));
    },
    phase(name) {
      element.dataset.phase = name;
      mark.replaceChildren(icon(name === "live" ? "check" : badge));
    },
  };
}
// Let long addresses wrap after a dot or slash.
function addressParts(text) {
  return text.split(/(?<=[./])/).flatMap((part, i) => (i ? [el("wbr", ""), part] : [part]));
}
function place(p, run) {
  const item = btn("", run, "place", p.symbol);
  item.append(div("", el("strong", "", p.title), el("small", "", p.note)));
  return item;
}
function freeName(base, taken) {
  let name = base;
  for (let i = 2; taken.includes(name); i++) name = base + i;
  return name;
}

const locationKinds = {
  hetzner: {
    type: "sftp",
    symbol: "box",
    title: t("hetzner_storage_box"),
    note: t("you_need_its_username_and_password"),
    name: "storagebox",
  },
  sftp: {
    type: "sftp",
    symbol: "server",
    title: t("another_sftp_server"),
    note: t("you_need_its_address_and_a"),
    name: "server",
  },
  s3: {
    type: "s3",
    symbol: "bucket",
    title: t("s3_storage"),
    note: t("amazon_cloudflare_r2_backblaze_and_others"),
    name: "bucket",
  },
  local: {
    type: "local",
    symbol: "folder",
    title: t("folder_on_this_server"),
    note: t("lost_too_if_this_server_is"),
    name: "disk",
  },
};

// A slow answer belongs to the window that asked for it. Somebody may have
// closed that window and opened another one by now.
function sameWindow() {
  const open = () => $("dialog").open && $("body").querySelector(".modal-head");
  const asked = open();
  return () => open() === asked;
}
// Call this when the work of a window is done. It closes the window and says
// whether the page may show the result. It may not when somebody went on to
// something else in the meantime.
function whenDone() {
  const same = sameWindow(),
    seq = revision;
  return () => {
    if (!same()) return seq === revision && !$("dialog").open;
    $("dialog").close();
    return true;
  };
}

// Ask one question at a time, test the connection, then save. The service
// uses an SFTP password once, to install its public key, and does not keep it.
//   copy:    also start a second copy of the selected account
//   find:    look for accounts to bring back from this place
//   current: an S3 location whose keys are being replaced
async function addLocation({ copy = false, find = false, current } = {}) {
  const account = active && !active.Held ? active.Name : "";
  const same = sameWindow();
  const { Storage } = await api("storage");
  if (!same()) return;
  const profiles = Storage.Profiles || [];
  const stores = (Storage.Repositories || []).filter((r) => r.Account === account);
  const used = new Set(find ? [] : stores.map((r) => r.Destination));
  const ready = profiles.filter(
    (p) => p.Available && !used.has(p.Name) && !profiles.some((c) => c.Root === p.Name && used.has(c.Name)),
  );
  const storageTitle = () => (find ? t("old_backups") : copy ? t("second_copy") : t("save_location"));
  const picture = linkPicture(
    {
      symbol: "server",
      title: t("this_server"),
      note: find ? t("the_new_server") : copy ? t("main_backup_2", { account }) : t("backups_start_here"),
    },
    {
      symbol: "box",
      title: storageTitle(),
      note: t("not_chosen_yet"),
      ghost: true,
    },
    "arrow",
  );
  picture.element.classList.toggle("incoming", find);
  const saved = current ? new URL(current.Address.slice(3)) : null;
  const [savedBucket, ...savedFolder] = saved ? saved.pathname.slice(1).split("/") : [""];
  const box = {
    name: storageName(current?.Name),
    host: field(),
    port: queueNumber(22, 1, 65535),
    user: field(),
    password: field("", "password"),
    folder: field("thebackup"),
    endpoint: field(saved?.host),
    bucket: field(savedBucket),
    region: field(current?.Region || "us-east-1"),
    prefix: field(savedFolder.join("/")),
    access: field(),
    secret: field("", "password"),
    path: field("/backup/thebackup"),
  };
  box.password.required = box.prefix.required = false;
  const label = (text, input, hint) =>
    el("label", "", text, input, ...(hint ? [el("small", "muted", hint)] : []));
  const nameField = label(t("name"), box.name, t("how_this_place_appears_in_thebackup"));
  const folderField = label(t("folder"), box.folder, t("created_if_it_does_not_exist"));
  const passwordHint = t("used_once_to_add_thebackups_key");
  // An input can sit in one form at a time, so build only the open flow.
  const questions = {
    hetzner: () => [
      {
        title: t("what_is_your_storage_box_username"),
        fields: [label(t("username"), box.user, t("it_looks_like_u123456_turn_on"))],
      },
      {
        title: t("and_its_password"),
        fields: [label(t("password"), box.password, passwordHint)],
        more: [folderField, nameField],
      },
    ],
    sftp: () => [
      {
        title: t("what_is_the_server_address"),
        fields: [div("field-pair", label(t("server"), box.host), label(t("port"), box.port))],
      },
      {
        title: t("how_do_you_sign_in"),
        fields: [
          label(t("username"), box.user),
          label(t("password"), box.password, t("leave_it_empty_if_you_add", { passwordHint })),
        ],
        more: [folderField, nameField],
      },
    ],
    s3: () => [
      {
        title: t("which_bucket"),
        fields: [
          label(t("endpoint"), box.endpoint, t("for_example_s3_eu_central_1")),
          div("field-pair even", label(t("bucket"), box.bucket), label(t("region"), box.region)),
        ],
      },
      {
        title: t("what_are_the_access_keys"),
        fields: [
          label(t("access_key"), box.access),
          label(t("secret_key"), box.secret, t("both_keys_are_stored_on_this")),
          ...(current ? [label(t("region"), box.region)] : []),
        ],
        ...(!current && { more: [label(t("folder_in_the_bucket_optional"), box.prefix), nameField] }),
      },
    ],
    local: () => [
      {
        title: t("which_folder"),
        fields: [label(t("folder"), box.path, t("use_a_separate_disk_if_you"))],
        more: [nameField],
      },
    ],
  };
  const encryption = encryptionChoice();
  encryption.box.onchange = () => picture.mark(encryption.box.checked ? "lock" : "arrow");
  let kind = current ? "s3" : "",
    step = current ? 1 : 0,
    connected = "";
  const value = (key) => box[key].value.trim();
  const host = () => (kind === "hetzner" ? (value("user") || "…") + ".your-storagebox.de" : value("host"));
  const address = () =>
    ({ hetzner: host, sftp: host, s3: () => value("bucket"), local: () => value("path") })[kind]() || "…";
  const draw = () => {
    const k = locationKinds[kind];
    picture.to({
      symbol: k.symbol,
      title: !find && k.type === "local" ? t("same_server") : storageTitle(),
      note: address(),
      same: !find && k.type === "local",
    });
  };
  for (const key of ["user", "host", "bucket", "path"]) box[key].oninput = draw;

  function show(title, ...items) {
    modal("box", title, ...items);
    $("body").prepend(picture.element);
  }
  function choose() {
    kind = "";
    picture.phase("");
    picture.to({
      symbol: "box",
      title: storageTitle(),
      note: t("not_chosen_yet"),
      ghost: true,
    });
    show(
      find
        ? t("where_are_your_backups")
        : copy
          ? t("where_should_the_second_copy_live")
          : t("where_do_you_want_to_save"),
      div(
        "places",
        ...(copy || find ? ready : []).map((p) =>
          place(
            {
              symbol: "check",
              title: placeName(p),
              note: t("already_connected") + " · " + storageKind(p.Type),
            },
            () => {
              const type = p.Type === "sftp" ? "sftp" : p.Type === "local" ? "local" : "s3";
              picture.to({
                symbol: locationKinds[type].symbol,
                title: !find && type === "local" ? t("same_server") : storageTitle(),
                note: placeName(p),
                same: !find && type === "local",
              });
              connected = p.Name;
              return connect(p.Type === "local");
            },
          ),
        ),
        ...Object.entries(locationKinds).map(([key, k]) =>
          place(find && key === "local" ? { ...k, note: t("a_disk_you_attached") } : k, () => {
            kind = key;
            step = 0;
            box.name.value = freeName(
              k.name,
              profiles.map((p) => p.Name),
            );
            draw();
            ask();
          }),
        ),
      ),
      ...(copy ? [encryption.label] : []),
    );
  }
  function ask() {
    const list = questions[kind](),
      q = list[step],
      last = step === list.length - 1;
    picture.phase("");
    const more = el(
      "details",
      "settings-more",
      el("summary", "", t("more_options")),
      div("storage-form", ...(q.more || [])),
    );
    const form = div("storage-form question", ...q.fields, ...(q.more ? [more] : []));
    const next = btn(
      last ? t("connect") : t("continue"),
      () => {
        for (const input of form.querySelectorAll("input")) {
          if (input.checkValidity()) continue;
          if (more.contains(input)) more.open = true;
          input.reportValidity();
          return;
        }
        if (last) return connect(kind === "local");
        step++;
        ask();
      },
      "primary",
    );
    form.onkeydown = (event) => {
      if (event.key === "Enter" && event.target.matches("input")) {
        event.preventDefault();
        next.click();
      }
    };
    const back = () => {
      if (!step || current) return current ? $("dialog").close() : choose();
      step--;
      ask();
    };
    show(q.title, form, div("actions", next, btn(current ? t("cancel") : t("back"), back, "link")));
    form.querySelector("input").focus();
  }
  // Show the identity before any password leaves this server.
  function confirmHost(found) {
    return new Promise((resolve) => {
      picture.phase("");
      show(
        t("is_this_your_server"),
        el(
          "p",
          kind === "hetzner" ? "bad" : "",
          kind === "hetzner"
            ? t("hetzner_does_not_list_this_fingerprint")
            : t("compare_this_fingerprint_with_the_one"),
        ),
        div("location-review", el("code", "", found.Fingerprint)),
        el(
          "details",
          "settings-more",
          el("summary", "", t("add_the_key_yourself_instead_of")),
          el("p", "", t("add_this_line_to_ssh_authorized")),
          div("location-review", el("code", "", found.PublicKey)),
        ),
        div(
          "actions",
          btn(t("yes_this_is_my_server"), () => resolve(true), "primary"),
          btn(t("back"), () => resolve(false), "link"),
        ),
      );
    });
  }
  function details() {
    const base = { Name: value("name"), Type: locationKinds[kind].type };
    if (base.Type === "local") return { ...base, Path: value("path") };
    if (base.Type === "s3")
      return {
        ...base,
        Endpoint: value("endpoint"),
        Bucket: value("bucket"),
        Region: value("region"),
        Folder: value("prefix"),
        AccessKey: value("access"),
        SecretKey: value("secret"),
      };
    return {
      ...base,
      Host: host(),
      Port: kind === "hetzner" ? 23 : box.port.valueAsNumber,
      User: value("user"),
      Folder: value("folder"),
    };
  }
  // Every row is one real request. A failed row keeps the server's reason.
  async function connect(local) {
    const list = div("checks");
    list.setAttribute("role", "status");
    const work = (busy, done, run) => async () => {
      const text = el("span", "", busy);
      const row = div("now", el("i", "", icon("check")), text);
      list.append(row);
      try {
        const result = await run();
        row.className = "ok";
        text.textContent = typeof done === "function" ? done(result) : done;
        return result;
      } catch (error) {
        row.className = "failed";
        text.append(el("small", "", error.message));
        throw error;
      }
    };
    const checking = () => {
      picture.phase("busy");
      show(t("checking_the_connection"), list);
    };
    const open = () => $("dialog").open && list.isConnected;
    checking();
    try {
      if (!connected) {
        const Location = details();
        if (Location.Type === "sftp") {
          const { LocationCheck: found } = await work(
            t("finding_the_server"),
            ({ LocationCheck: c }) =>
              c.Provider ? t("server_found_identity_matches", { provider: c.Provider }) : t("server_found"),
            () => api("probeLocation", { Location }),
          )();
          if (!open()) return;
          if (!found.Provider) {
            if (!(await confirmHost(found))) return ask();
            checking();
          }
          Object.assign(Location, { Password: box.password.value, Fingerprint: found.Fingerprint });
        }
        const [busy, done] = {
          sftp: [t("signing_in_and_writing_a_test"), t("signed_in_test_file_written_and")],
          s3: [t("opening_the_bucket"), t("bucket_opened")],
          local: [t("checking_the_folder"), t("folder_ready")],
        }[Location.Type];
        await work(busy, done, () => api("saveLocation", { Location }))();
        box.password.value = box.secret.value = "";
        connected = Location.Name;
      }
      if (copy) await work(t("creating_the_copy"), t("copy_created"), () => attach(local))();
      if (find) {
        const { Found } = await work(
          t("looking_for_accounts"),
          ({ Found: all }) => t("accounts_found", { count: all?.length || 0 }),
          () => api("findAccounts", { Destination: connected }),
        )();
        if (open()) pickAccounts(picture, connected, Found || [], () => addLocation({ find }));
        return;
      }
    } catch (error) {
      if (error.locked || error.privacy) throw error;
      if (!open()) return;
      picture.phase("");
      $("modalTitle").textContent =
        connected && copy ? t("the_copy_could_not_be_created") : t("could_not_connect");
      $("body").querySelector(".modal-foot")?.remove();
      $("body").append(
        div(
          "modal-foot",
          ...(connected
            ? [
                btn(t("back"), () => addLocation({ copy, find })),
                btn(t("try_again"), () => connect(local), "primary"),
              ]
            : [btn(t("try_again"), () => connect(local)), btn(t("change_details"), ask, "primary")]),
        ),
      );
      return;
    }
    const watching = open();
    await load(active?.Name, tab);
    if (watching && open()) finish(list, local);
    else
      notice(
        current ? t("keys_updated") : copy ? t("second_copy_added") : t("is_ready_to_use", { connected }),
      );
  }
  async function attach(local) {
    const { Storage: fresh } = await api("storage");
    const p = fresh.Profiles.find((x) => x.Name === connected);
    const labels = fresh.Repositories.filter((r) => r.Account === account).map((r) => r.Label);
    await api(
      "attachStorage",
      {
        Destination: connected,
        Approval: p?.Version,
        Target: freeName(local ? "second" : "offsite", labels),
        Encrypted: encryption.box.checked,
      },
      account,
    );
  }
  function finish(list, local) {
    picture.phase("live");
    const done = btn(t("done"), () => $("dialog").close(), copy ? "link" : "primary");
    const copying = copy && state.Points?.length;
    show(
      current ? t("keys_updated_2") : t("connected"),
      list,
      el(
        "p",
        "",
        copy
          ? t("every_new_backup_of_is_also", { account })
          : current
            ? t("new_backups_use_these_keys")
            : t("you_can_now_choose_for_any", { connected }),
      ),
      ...(local ? [el("p", "warn", t("this_is_on_the_same_server"))] : []),
      ...(copy && encryption.box.checked ? [el("p", "", t("update_the_recovery_vault_so_it"))] : []),
      div(
        "actions",
        ...(copying ? [btn(t("copy_existing_backups_now"), () => submit("sync", {}), "primary")] : []),
        ...(!copy && !current && account
          ? [
              btn(t("use_it_for", { account }), () => {
                copy = true;
                return connect(local);
              }),
            ]
          : []),
        done,
      ),
    );
  }
  if (current) {
    draw();
    ask();
  } else choose();
}

function removeLocation(p) {
  modal(
    "bin",
    t("remove", { name: p.Name }),
    el("p", "", t("thebackup_forgets_this_location_files_already")),
    div(
      "actions",
      btn(t("cancel"), () => $("dialog").close()),
      btn(
        t("remove_location"),
        async () => {
          await api("removeLocation", { Destination: p.Name, Approval: p.Version });
          await refreshStorage(t("location_removed"));
        },
        "bad",
      ),
    ),
  );
}

// The first thing an administrator needs from Settings is where the data goes.
function savedTo(account) {
  const list = div("saved-list", el("p", "muted", t("reading_storage_settings")));
  const advice = el("p", "saved-advice");
  api("storage", {}, account)
    .then(({ Storage }) => {
      if (!list.isConnected || active?.Name !== account) return;
      const stores = Storage.Repositories.filter((r) => r.Account === account);
      list.replaceChildren(
        ...stores.map((r) =>
          div(
            "saved-place",
            icon(r.Type === "local" ? "storage" : "vault"),
            div(
              "grow",
              el(
                "strong",
                "",
                (r.Label ? t("copy") + " · " + r.Label : t("main_backup")) + " · " + storageKind(r.Type),
              ),
              el("code", "", r.Address),
            ),
          ),
        ),
      );
      const offsite = stores.some((r) => r.Type !== "local");
      advice.className = "saved-advice " + (offsite ? "ok" : "warn");
      advice.textContent = offsite ? t("a_copy_is_kept_away_from") : t("every_backup_is_on_this_server");
      actions.replaceChildren(
        ...(active.Held
          ? []
          : [
              btn(
                stores.length > 1 ? t("add_another_copy") : t("add_a_second_copy"),
                () => addLocation({ copy: true }),
                offsite ? "" : "primary",
                "plus",
              ),
            ]),
        btn(t("manage_storage"), () => load(account, "storage"), "", "storage"),
      );
    })
    .catch((error) => {
      list.replaceChildren(el("p", "bad", error.message));
    });
  const actions = div("actions");
  return [list, advice, actions];
}
