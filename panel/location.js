const storageKinds = { local: "This server", sftp: "SFTP", s3: "S3", b2: "Backblaze B2", azure: "Azure", gs: "Google Cloud" };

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
  if (type === "password") for (const mark of ["1pIgnore", "lpignore", "bwignore"]) box.dataset[mark] = "true";
  return box;
}

// A picture of two ends and the line between them. It repeats what the text
// says, so screen readers skip it.
function linkPicture(from, to, badge = "lock") {
  const node = (n) =>
    div(
      "link-node" + (n.ghost ? " ghost" : ""),
      icon(n.symbol),
      div("", el("strong", "", n.title), el("small", "", ...addressParts(n.note))),
    );
  const mark = el("span", "link-badge", icon(badge));
  const wire = div("link-wire", ...[1, 2, 3].map(() => el("span", "link-dot")), mark);
  let end = node(to);
  const element = div("link-stage", div("link-map", node(from), wire, end));
  element.setAttribute("aria-hidden", "true");
  return {
    element,
    to(n) {
      const next = node(n);
      end.replaceWith(next);
      end = next;
      element.classList.toggle("same", !!n.same);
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
    title: "Hetzner Storage Box",
    note: "You need its username and password",
    name: "storagebox",
  },
  sftp: {
    type: "sftp",
    symbol: "server",
    title: "Another SFTP server",
    note: "You need its address and a login",
    name: "server",
  },
  s3: {
    type: "s3",
    symbol: "bucket",
    title: "S3 storage",
    note: "Amazon, Cloudflare R2, Backblaze and others",
    name: "bucket",
  },
  local: {
    type: "local",
    symbol: "folder",
    title: "Folder on this server",
    note: "Lost too if this server is lost",
    name: "disk",
  },
};

// Ask one question at a time, test the connection, then save. The service
// uses an SFTP password once, to install its public key, and does not keep it.
//   copy:    also start a second copy of the selected account
//   current: an S3 location whose keys are being replaced
async function addLocation({ copy = false, current } = {}) {
  const account = active && !active.Held ? active.Name : "";
  const { Storage } = await api("storage");
  const profiles = Storage.Profiles || [];
  const stores = (Storage.Repositories || []).filter((r) => r.Account === account);
  const used = new Set(stores.map((r) => r.Destination));
  const ready = profiles.filter(
    (p) => p.Available && !used.has(p.Name) && !profiles.some((c) => c.Root === p.Name && used.has(c.Name)),
  );
  const picture = linkPicture(
    { symbol: "server", title: "This server", note: copy ? account + ", main backup" : "Backups start here" },
    { symbol: "box", title: copy ? "Second copy" : "Save location", note: "Not chosen yet", ghost: true },
  );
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
    region: field("us-east-1"),
    prefix: field(savedFolder.join("/")),
    access: field(),
    secret: field("", "password"),
    path: field("/backup/thebackup"),
  };
  box.password.required = box.prefix.required = false;
  const label = (text, input, hint) =>
    el("label", "", text, input, ...(hint ? [el("small", "muted", hint)] : []));
  const nameField = label("Name", box.name, "How this place appears in TheBackup.");
  const folderField = label("Folder", box.folder, "Created if it does not exist. Start with / for an absolute path.");
  const passwordHint = "Used once to add TheBackup’s key. It is not saved.";
  // An input can sit in one form at a time, so build only the open flow.
  const questions = {
    hetzner: () => [
      {
        title: "What is your storage box username?",
        fields: [label("Username", box.user, "It looks like u123456. Turn on SSH Support for the box at Hetzner first.")],
      },
      {
        title: "And its password?",
        fields: [label("Password", box.password, passwordHint)],
        more: [folderField, nameField],
      },
    ],
    sftp: () => [
      {
        title: "What is the server address?",
        fields: [div("field-pair", label("Server", box.host), label("Port", box.port))],
      },
      {
        title: "How do you sign in?",
        fields: [
          label("Username", box.user),
          label("Password", box.password, passwordHint + " Leave it empty if you add the key yourself."),
        ],
        more: [folderField, nameField],
      },
    ],
    s3: () => [
      {
        title: "Which bucket?",
        fields: [
          label("Endpoint", box.endpoint, "For example s3.eu-central-1.amazonaws.com"),
          div("field-pair even", label("Bucket", box.bucket), label("Region", box.region)),
        ],
      },
      {
        title: "What are the access keys?",
        fields: [
          label("Access key", box.access),
          label("Secret key", box.secret, "Both keys are stored on this server, readable by root only."),
        ],
        more: current ? [label("Region", box.region)] : [label("Folder in the bucket (optional)", box.prefix), nameField],
      },
    ],
    local: () => [
      {
        title: "Which folder?",
        fields: [label("Folder", box.path, "Use a separate disk if you can. Created if it does not exist.")],
        more: [nameField],
      },
    ],
  };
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
      title: k.type === "local" ? "Same server" : copy ? "Second copy" : "Save location",
      note: address(),
      same: k.type === "local",
    });
  };
  for (const key of ["user", "host", "bucket", "path"]) box[key].oninput = draw;

  function show(title, ...items) {
    modal(title, ...items);
    $("body").prepend(picture.element);
  }
  function choose() {
    kind = "";
    picture.phase("");
    picture.to({ symbol: "box", title: copy ? "Second copy" : "Save location", note: "Not chosen yet", ghost: true });
    show(
      copy ? "Where should the second copy live?" : "Where do you want to save backups?",
      div(
        "places",
        ...(copy ? ready : []).map((p) =>
          place({ symbol: "check", title: p.Name, note: "Already connected · " + storageKind(p.Type) }, () => {
            const type = p.Type === "sftp" ? "sftp" : p.Type === "local" ? "local" : "s3";
            picture.to({
              symbol: locationKinds[type].symbol,
              title: type === "local" ? "Same server" : "Second copy",
              note: p.Name,
              same: type === "local",
            });
            connected = p.Name;
            return connect(p.Type === "local");
          }),
        ),
        ...Object.entries(locationKinds).map(([key, k]) =>
          place(k, () => {
            kind = key;
            step = 0;
            box.name.value = freeName(k.name, profiles.map((p) => p.Name));
            draw();
            ask();
          }),
        ),
      ),
    );
  }
  function ask() {
    const list = questions[kind](),
      q = list[step],
      last = step === list.length - 1;
    picture.phase("");
    const more = el("details", "settings-more", el("summary", "", "More options"), div("storage-form", ...(q.more || [])));
    const form = div("storage-form question", ...q.fields, ...(q.more ? [more] : []));
    const next = btn(
      last ? "Connect" : "Continue",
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
    show(q.title, form, div("actions", next, btn(current ? "Cancel" : "Back", back, "link")));
    form.querySelector("input").focus();
  }
  // Show the identity before any password leaves this server.
  function confirmHost(found) {
    return new Promise((resolve) => {
      picture.phase("");
      show(
        "Is this your server?",
        el(
          "p",
          kind === "hetzner" ? "bad" : "",
          kind === "hetzner"
            ? "Hetzner does not list this fingerprint for its storage boxes. Check with Hetzner before you continue."
            : "Compare this fingerprint with the one from your provider.",
        ),
        div("location-review", el("code", "", found.Fingerprint)),
        el(
          "details",
          "settings-more",
          el("summary", "", "Add the key yourself instead of using a password"),
          el("p", "", "Add this line to .ssh/authorized_keys on the server."),
          div("location-review", el("code", "", found.PublicKey)),
        ),
        div(
          "actions",
          btn("Yes, this is my server", () => resolve(true), "primary"),
          btn("Back", () => resolve(false), "link"),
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
      show("Checking the connection", list);
    };
    const open = () => $("dialog").open && list.isConnected;
    checking();
    try {
      if (!connected) {
        const Location = details();
        if (Location.Type === "sftp") {
          const { LocationCheck: found } = await work(
            "Finding the server",
            ({ LocationCheck: c }) =>
              c.Provider ? "Server found, identity matches " + c.Provider : "Server found",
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
          sftp: ["Signing in and writing a test file", "Signed in, test file written and removed"],
          s3: ["Opening the bucket", "Bucket opened"],
          local: ["Checking the folder", "Folder ready"],
        }[Location.Type];
        await work(busy, done, () => api("saveLocation", { Location }))();
        box.password.value = box.secret.value = "";
        connected = Location.Name;
      }
      if (copy) await work("Creating the encrypted copy", "Encrypted copy created", () => attach(local))();
    } catch (error) {
      if (error.locked || error.privacy) throw error;
      if (!open()) return;
      picture.phase("");
      $("modalTitle").textContent = connected ? "The copy could not be created" : "Could not connect";
      $("body").append(
        div(
          "actions",
          ...(connected
            ? [btn("Try again", () => connect(local), "primary"), btn("Back", () => addLocation({ copy }), "link")]
            : [btn("Change details", ask, "primary"), btn("Try again", () => connect(local), "link")]),
        ),
      );
      return;
    }
    const watching = open();
    await load(active?.Name, tab);
    if (watching && open()) finish(list, local);
    else notice(current ? "Keys updated." : copy ? "Second copy added." : connected + " is ready to use.");
  }
  async function attach(local) {
    const { Storage: fresh } = await api("storage");
    const p = fresh.Profiles.find((x) => x.Name === connected);
    const labels = fresh.Repositories.filter((r) => r.Account === account).map((r) => r.Label);
    await api(
      "attachStorage",
      { Destination: connected, Approval: p?.Version, Target: freeName(local ? "second" : "offsite", labels) },
      account,
    );
  }
  function finish(list, local) {
    picture.phase("live");
    const done = btn("Done", () => $("dialog").close(), copy ? "link" : "primary");
    const copying = copy && state.Points?.length;
    show(
      current ? "Keys updated" : "Connected",
      list,
      el(
        "p",
        "",
        copy
          ? "Every new backup of " + account + " is also saved here."
          : current
            ? "New backups use these keys."
            : "You can now choose " + connected + " for any account.",
      ),
      ...(local ? [el("p", "warn", "This is on the same server. Keep a copy elsewhere too.")] : []),
      ...(copy && !active?.Pilot
        ? [el("p", "", "Update the recovery vault, so it includes the key of this copy.")]
        : []),
      div(
        "actions",
        ...(copying ? [btn("Copy existing backups now", () => submit("sync", {}), "primary")] : []),
        ...(!copy && !current && account
          ? [
              btn("Use it for " + account, () => {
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
    "Remove " + p.Name + "?",
    el("p", "", "TheBackup forgets this location. Files already stored there stay in place."),
    div(
      "actions",
      btn("Cancel", () => $("dialog").close()),
      btn(
        "Remove location",
        async () => {
          await api("removeLocation", { Destination: p.Name, Approval: p.Version });
          await refreshStorage("Location removed.");
        },
        "bad",
      ),
    ),
  );
}

// The first thing an administrator needs from Settings is where the data goes.
function savedTo(account) {
  const list = div("saved-list", el("p", "muted", "Reading storage settings…"));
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
              el("strong", "", (r.Label ? "Copy · " + r.Label : "Main backup") + " · " + storageKind(r.Type)),
              el("code", "", r.Address),
            ),
          ),
        ),
      );
      const offsite = stores.some((r) => r.Type !== "local");
      advice.className = "saved-advice " + (offsite ? "ok" : "warn");
      advice.textContent = offsite
        ? "A copy is kept away from this server."
        : "Every backup is on this server. If the server is lost, these backups are lost too. Add a second copy elsewhere.";
      actions.replaceChildren(
        ...(active.Held
          ? []
          : [btn(stores.length > 1 ? "Add another copy" : "Add a second copy", () => addLocation({ copy: true }), offsite ? "" : "primary", "plus")]),
        btn("Manage storage", () => load(account, "storage"), "", "storage"),
      );
    })
    .catch((error) => {
      list.replaceChildren(el("p", "bad", error.message));
    });
  const actions = div("actions");
  return [list, advice, actions];
}
