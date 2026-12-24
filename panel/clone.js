const cloneParts = {
  home: t("home_files"),
  mysql: t("mysql_and_users"),
  postgres: t("postgresql_and_users"),
  mailconfig: t("email_settings"),
  mail: t("email_messages"),
  ftp: t("ftp_accounts"),
  dns: t("dns_zones"),
  ssl: t("ssl_certificates"),
  cron: t("cron_jobs"),
};

async function editClone(g) {
  const seq = ++revision;
  const [{ ClonePeers: peers = [] }, filters] = await Promise.all([api("clonePeers"), api("groupJobs")]);
  if (seq !== revision || tab !== "plans") return;
  if (!peers.length) {
    modal(
      "copy",
      t("pair_a_receiving_server"),
      el("p", "", t("use_a_dedicated_ssh_key_and")),
      el("p", "", t("on_the_destination_allow_the_accounts")),
      el("code", "condition-target", "thebackup clone-allow east --refresh alice"),
      el("p", "", t("restrict_the_source_key_to_the")),
      el("code", "condition-target", 'restrict,command="/usr/local/thebackup/thebackup clone-receive east"'),
      el("p", "", t("on_this_server_register_the_verified")),
      el("code", "condition-target", "thebackup clone-add standby my-ssh-alias"),
      div(
        "actions",
        btn(t("close"), () => $("dialog").close()),
        btn(
          t("check_again"),
          async () => {
            $("dialog").close();
            await editClone(g);
          },
          "primary",
        ),
      ),
    );
    return;
  }
  const job = g || { Plan: {}, Clone: { Skip: ["cron"], Suspend: true } };
  editPlan(job.Plan, job, filters.Filters || [], filters.Groups || [], peers);
}

function cloneEditor(c, peers) {
  const target = el("select", "");
  target.required = true;
  target.append(new Option(t("select_a_paired_server"), ""));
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
  owner.placeholder = pkg.placeholder = t("use_the_account_package");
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
        ? t("the_saved_pairing_has_changed_choose")
        : t("only_servers_paired_by_root_are")
      : peer.Refresh
        ? t("only_accounts_previously_created_by_this")
        : t("the_receiving_server_allows_new_accounts");
  }
  target.onchange = () => {
    refresh.checked = false;
    changed();
  };
  changed();
  return {
    element: div(
      "clone-editor",
      el("label", "path-field", t("receiving_server"), target),
      desc,
      el("label", "", refresh, t("refresh_accounts_this_pairing_created")),
      el("label", "", suspend, t("suspend_the_destination_account_after_restore")),
      el("p", "muted", t("use_an_isolated_standby_sites_and")),
      el(
        "details",
        "",
        el("summary", "", t("destination_owner_and_package")),
        el("label", "path-field", t("owner_override"), owner),
        el("label", "path-field", t("package_override"), pkg),
      ),
      el("h2", "subhead", t("account_contents")),
      el("p", "muted", t("panel_settings_are_required_leave_cron")),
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
    t("clone_to_2", { peer: c.Peer }) +
    " · " +
    (c.Refresh ? t("create_and_refresh") : t("create_only")) +
    (c.Suspend ? " · " + t("suspend_after_restore") : "")
  );
}

function confirmClone(g, run, proceed, members, jobs = []) {
  const c = g.Clone;
  const typed = el("input", "");
  typed.type = "text";
  typed.autocomplete = "off";
  typed.spellcheck = false;
  typed.autocapitalize = "none";
  const commit = btn(
    run ? t("start_clone") : t("save_clone_job"),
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
  modal(
    "copy",
    run ? t("clone_matching_accounts") : t("enable_this_clone_job"),
    div(
      "creation-confirm clone-private",
      el("p", "muted", g.Plan.Name),
      div(
        "clone-route",
        div("", el("small", "", t("source")), el("strong", "", t("this_server"))),
        icon("arrow"),
        div("", el("small", "", t("destination")), el("strong", "", c.Peer)),
      ),
      el("p", "", c.Refresh ? t("this_can_replace_live_data_on") : t("only_new_accounts_can_be_created")),
      el(
        "p",
        c.Suspend ? "muted" : "bad",
        c.Suspend
          ? t("the_receiver_will_suspend_each_account")
          : t("destination_accounts_can_become_active_immediately"),
      ),
      el("p", "muted", [t("panel_settings"), ...selected].join(" · ")),
      ...(g.Plan.Scope.Exclude?.length
        ? [el("p", "muted", t("excluded_paths") + " · " + g.Plan.Scope.Exclude.join(", "))]
        : []),
      ...(c.Owner || c.Package
        ? [
            el(
              "p",
              "",
              t("owner") +
                " · " +
                t("package_2", { owner: c.Owner || t("from_package") }) +
                " · " +
                (c.Package || t("from_package")),
            ),
          ]
        : []),
      ...(!run
        ? [
            el("p", "", sharedTiming(g, jobs)),
            el("p", "muted", t("account_selection") + " · " + describeGroup(g.Filter)),
          ]
        : []),
      ...(members ? [showMembers(members)] : []),
      el("label", "mail-field", t("type_to_confirm_4", { peer: c.Peer }), typed),
      div(
        "actions ftp-actions",
        btn(t("cancel"), () => $("dialog").close()),
        commit,
      ),
    ),
  );
}
