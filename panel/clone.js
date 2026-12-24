const cloneParts = {
  home: "Home files",
  mysql: "MySQL and users",
  postgres: "PostgreSQL and users",
  mailconfig: "Email settings",
  mail: "Email messages",
  ftp: "FTP accounts",
  dns: "DNS zones",
  ssl: "SSL certificates",
  cron: "Cron jobs",
};

async function editClone(g, library) {
  const seq = ++revision;
  const [{ ClonePeers: peers = [] }, filters] = await Promise.all([
    api("clonePeers"),
    library ? Promise.resolve({ Filters: library }) : api("accountFilters"),
  ]);
  if (seq !== revision || tab !== "plans") return;
  if (!peers.length) {
    modal(
      "Pair a receiving server",
      el(
        "p",
        "",
        "Use a dedicated SSH key and verify the host key before pairing. Only root can register a server.",
      ),
      el("p", "", "On the destination, allow the accounts that may be created."),
      el("code", "condition-target", "thebackup clone-allow east --refresh alice"),
      el(
        "p",
        "",
        "Restrict the source key to the receiver command in the destination’s authorized_keys file.",
      ),
      el("code", "condition-target", 'restrict,command="/usr/local/thebackup/thebackup clone-receive east"'),
      el("p", "", "On this server, register the verified SSH alias under a short name."),
      el("code", "condition-target", "thebackup clone-add standby my-ssh-alias"),
      div(
        "actions",
        btn("Close", () => $("dialog").close()),
        btn(
          "Check again",
          async () => {
            $("dialog").close();
            await editClone(g, library);
          },
          "primary",
        ),
      ),
    );
    return;
  }
  const job = g || { Plan: {}, Clone: { Skip: ["cron"], Suspend: true } };
  editPlan(job.Plan, job, filters.Filters || [], peers);
}

function cloneEditor(c, peers) {
  const target = el("select", "");
  target.required = true;
  target.append(new Option("Select a paired server", ""));
  for (const p of peers) target.append(new Option(p.Name, p.Name));
  const paired = peers.find((p) => p.Name === c.Peer && p.Version === c.Version);
  target.value = paired?.Name || "";
  const check = (checked) => {
    const box = el("input", "");
    box.type = "checkbox";
    box.checked = checked;
    return box;
  };
  const refresh = check(!!c.Refresh),
    suspend = check(!!c.Suspend);
  const owner = el("input", ""),
    pkg = el("input", "");
  owner.value = c.Owner || "";
  owner.maxLength = 16;
  pkg.value = c.Package || "";
  pkg.maxLength = 128;
  owner.placeholder = pkg.placeholder = "Use the account package";
  const desc = el("p", "muted");
  desc.setAttribute("role", "status");
  const fields = {},
    parts = div("plan-parts");
  for (const [key, title] of Object.entries(cloneParts)) {
    const box = check(!c.Skip?.includes(key));
    fields[key] = box;
    parts.append(el("label", "", box, title));
  }
  fields.mailconfig.onchange = () => {
    fields.mail.disabled = !fields.mailconfig.checked;
    if (fields.mail.disabled) fields.mail.checked = false;
  };
  fields.mailconfig.onchange();
  function changed() {
    const peer = peers.find((p) => p.Name === target.value);
    refresh.disabled = !peer?.Refresh;
    if (refresh.disabled) refresh.checked = false;
    desc.textContent = !peer
      ? c.Peer
        ? "The saved pairing has changed. Choose the server again."
        : "Only servers paired by root are listed."
      : peer.Refresh
        ? "Only accounts previously created by this pairing can be refreshed."
        : "The receiving server allows new accounts only.";
  }
  target.onchange = () => {
    refresh.checked = false;
    changed();
  };
  changed();
  return {
    element: div(
      "clone-editor",
      el("label", "path-field", "Receiving server", target),
      desc,
      el("label", "", refresh, "Refresh accounts this pairing created"),
      el("label", "", suspend, "Suspend the destination account after restore"),
      el(
        "p",
        "muted",
        "Use an isolated standby. Sites and mail can start during a restore, before suspension takes effect.",
      ),
      el(
        "details",
        "",
        el("summary", "", "Destination owner and package"),
        el("label", "path-field", "Owner override", owner),
        el("label", "path-field", "Package override", pkg),
      ),
      el("h2", "subhead", "Account contents"),
      el("p", "muted", "Panel settings are required. Leave cron jobs off to avoid running work twice."),
      parts,
    ),
    read() {
      if (!target.reportValidity()) return;
      const peer = peers.find((p) => p.Name === target.value);
      return {
        Peer: peer.Name,
        Version: peer.Version,
        Refresh: refresh.checked,
        Suspend: suspend.checked,
        Owner: owner.value.trim(),
        Package: pkg.value.trim(),
        Skip: Object.keys(fields).filter((key) => !fields[key].checked),
      };
    },
  };
}

function cloneDescription(c) {
  return (
    "Clone to " +
    c.Peer +
    " · " +
    (c.Refresh ? "Create and refresh" : "Create only") +
    (c.Suspend ? " · Suspend after restore" : "")
  );
}

function confirmClone(g, run, proceed, members) {
  const c = g.Clone;
  const typed = el("input", "");
  typed.type = "text";
  typed.autocomplete = "off";
  typed.spellcheck = false;
  typed.autocapitalize = "none";
  const commit = btn(
    run ? "Start clone" : "Save clone job",
    () => {
      if (typed.value === c.Peer) return proceed(typed.value);
    },
    "primary",
  );
  commit.disabled = true;
  typed.oninput = () => {
    commit.disabled = typed.value !== c.Peer;
  };
  const selected = Object.entries(cloneParts)
    .filter(([key]) => !c.Skip?.includes(key))
    .map(([, label]) => label);
  const times = g.Plan.Times || [];
  modal(
    run ? "Clone matching accounts?" : "Enable this clone job?",
    div(
      "creation-confirm clone-private",
      el("p", "muted", g.Plan.Name),
      div(
        "clone-route",
        div("", el("small", "", "Source"), el("strong", "", "This server")),
        icon("arrow"),
        div("", el("small", "", "Destination"), el("strong", "", c.Peer)),
      ),
      el(
        "p",
        "",
        c.Refresh
          ? "This can replace live data on accounts created by this pairing. Other existing accounts are refused."
          : "Only new accounts can be created.",
      ),
      el(
        "p",
        c.Suspend ? "muted" : "bad",
        c.Suspend
          ? "The receiver will suspend each account after restore."
          : "Destination accounts can become active immediately.",
      ),
      el("p", "muted", ["Panel settings", ...selected].join(" · ")),
      ...(g.Plan.Scope.Exclude?.length
        ? [el("p", "muted", "Excluded paths · " + g.Plan.Scope.Exclude.join(", "))]
        : []),
      ...(c.Owner || c.Package
        ? [
            el(
              "p",
              "",
              "Owner · " + (c.Owner || "From package") + " / Package · " + (c.Package || "From package"),
            ),
          ]
        : []),
      ...(!run
        ? [
            el("p", "", times.length ? times.map(describeTime).join(" · ") : "Manual runs only"),
            el("p", "muted", "Account selection · " + describeGroup(g.Filter)),
          ]
        : []),
      ...(members ? [showMembers(members)] : []),
      el("label", "mail-field", "Type " + c.Peer + " to confirm", typed),
      div(
        "actions ftp-actions",
        btn("Cancel", () => $("dialog").close()),
        commit,
      ),
    ),
  );
}
