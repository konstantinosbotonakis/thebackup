const resellerSections = [
  [
    t("files_and_backups"),
    {
      backup: t("request_a_full_backup"),
      browse: t("browse_home_files_and_compare_versions"),
      copy: t("restore_a_separate_home_copy"),
      download: t("download_home_files_and_archives"),
      original: t("restore_files_in_place_and_undo"),
    },
  ],
  [
    t("databases_2"),
    {
      mysqlRestore: t("restore_mysql_or_mariadb_copies"),
      mysqlReplace: t("replace_mysql_or_mariadb_databases_and"),
      mysqlDownload: t("download_mysql_or_mariadb_dumps"),
      mysqlUsers: t("export_and_restore_mysql_or_mariadb"),
      postgresRestore: t("restore_postgresql_copies"),
      postgresReplace: t("replace_postgresql_databases_and_undo"),
      postgresDownload: t("download_postgresql_dumps"),
      postgresUsers: t("export_and_restore_postgresql_users_and"),
    },
  ],
  [
    t("email"),
    {
      mail: t("read_and_recover_email_messages"),
      mailboxes: t("recreate_mailboxes_and_restore_quotas"),
      mailRestrictions: t("reapply_saved_mailbox_restrictions"),
      forwarders: t("restore_address_forwarders"),
      domainForwarders: t("restore_domain_forwarders"),
      defaultAddresses: t("change_default_email_addresses_and_undo"),
      globalFilters: t("restore_global_email_filters_and_undo"),
      mailboxFilters: t("restore_mailbox_filters_and_undo"),
    },
  ],
  [
    t("account_services"),
    {
      dns: t("restore_dns_records"),
      ssl: t("install_ssl_certificates"),
      ftp: t("restore_ftp_accounts_and_settings"),
      cron: t("read_and_restore_cron_jobs"),
    },
  ],
];
const resellerLabels = Object.assign({}, ...resellerSections.map(([, labels]) => labels));
const resellerCan = (key) => active?.Role !== "Reseller" || active.Rights?.[key] === true;
const resellerButton = () => btn(t("reseller_defaults"), () => resellerSettings(""), "", "accounts");
const managedMailPath = (path) =>
  /^homedir\/(?:mail(?:\/|$)|etc\/[^/]+\/(?:passwd|shadow|quota|@pwcache)(?:\/|$)|\.cpanel\/email_accounts(?:\.json|_count)$)/.test(
    path,
  );
const canRecoverHome = (point, path) =>
  !active.HoldApproval &&
  !active.Directory &&
  (resellerCan("copy") ||
    ((isAdmin() || state.OriginalRestore) && pointPart(point, "home") && !managedMailPath(path)));

async function resellerSettings(account) {
  const global = !account,
    seq = ++browseID;
  const title = global ? t("reseller_defaults") : t("reseller_access");
  modal("accounts", title, el("p", "", t("checking_permissions_and_current_ownership")));
  const { Reseller: v } = await api(global ? "resellerDefaults" : "resellerPermissions", {}, account);
  if (seq !== browseID || !$("dialog").open) return;
  const owner = v.Owner;
  const builtIn = (key) =>
    key === "backup"
      ? global
        ? "account"
        : v.OnDemand
          ? "allow"
          : "deny"
      : ["browse", "copy", "download"].includes(key)
        ? "allow"
        : "deny";
  const defaultValue = (key) => v.Defaults?.[key] || builtIn(key);
  const ruleNames = { allow: t("allow"), deny: t("deny"), never: t("never"), account: t("account_setting") };
  const selectors = {},
    results = {};
  const content = div("grant-list grant-private");
  const impact = global
    ? t("changes_affect_all_linked_accounts_and")
    : t("changes_invalidate_this_accounts_previous_reseller");
  const context = () =>
    el(
      "p",
      "grant-context grant-private modal-note",
      global
        ? t("all_linked_accounts_on_this_server")
        : account + " · " + (owner ? t("current_owner", { owner }) : t("no_verified_reseller_owner")),
    );
  const security = () => el("p", "muted", t("home_copies_and_downloads_can_include"));
  const note = el("p", "muted");
  note.setAttribute("role", "status");
  const choices = global
    ? { allow: t("allow"), deny: t("deny"), never: t("never") }
    : { allow: t("allow"), deny: t("deny") };
  for (const [heading, labels] of resellerSections) {
    content.append(el("h3", "grant-heading", heading));
    for (const [key, label] of Object.entries(labels)) {
      const select = el("select", "");
      select.setAttribute("aria-label", label);
      select.append(
        new Option(
          global
            ? t("built_in") + " · " + ruleNames[builtIn(key)]
            : t("inherit") + " · " + ruleNames[defaultValue(key)],
          "",
        ),
      );
      for (const [value, name] of Object.entries(choices)) select.append(new Option(name, value));
      const locked = !global && v.Defaults?.[key] === "never";
      select.value = locked ? "" : (global ? v.Defaults : v.Active ? v.Overrides : null)?.[key] || "";
      select.disabled = locked;
      const result = el("small", "");
      result.id = "grant-" + key;
      select.setAttribute("aria-describedby", result.id);
      select.onchange = update;
      selectors[key] = select;
      results[key] = result;
      content.append(div("grant-row", div("grow", el("strong", "", label), result), select));
    }
  }
  const outcomes = {
    allow: t("allowed"),
    deny: t("denied"),
    never: t("never") + " · " + t("locked"),
    account: t("follows_on_demand_setting"),
    browsing: t("needs_browsing"),
    restore: t("needs_copy_restore"),
    mailboxes: t("needs_mailbox_settings"),
  };
  function effective() {
    const rules = {};
    for (const [key, select] of Object.entries(selectors)) {
      const value = select.value;
      rules[key] = value || (global ? builtIn(key) : defaultValue(key));
    }
    if (rules.browse !== "allow")
      for (const key of ["copy", "download", "original"]) if (rules[key] === "allow") rules[key] = "browsing";
    for (const engine of ["mysql", "postgres"])
      if (rules[engine + "Restore"] !== "allow" && rules[engine + "Replace"] === "allow")
        rules[engine + "Replace"] = "restore";
    if (rules.mailboxes !== "allow" && rules.mailRestrictions === "allow")
      rules.mailRestrictions = "mailboxes";
    return rules;
  }
  function update() {
    const rules = effective();
    for (const [key, value] of Object.entries(rules)) {
      results[key].textContent = outcomes[value];
      if (!global && v.Active && value === "never" && v.Overrides?.[key]) {
        results[key].textContent += " · " + t("suspended_2", { value: choices[v.Overrides[key]] });
      }
      results[key].className = value === "allow" ? "ok" : value === "never" ? "bad" : "muted";
    }
    note.textContent =
      t("allowed_2", { count: Object.values(rules).filter((v) => v === "allow").length }) +
      " · " +
      t("permissions", { count: Object.keys(rules).length });
  }
  function review(revoke) {
    const rules = Object.fromEntries(
      Object.entries(selectors)
        .filter(([, s]) => s.value && !s.disabled)
        .map(([k, s]) => [k, s.value]),
    );
    const confirm = btn(
      revoke
        ? t("revoke_access")
        : global
          ? t("apply_defaults")
          : v.Active
            ? t("save_permissions")
            : t("grant_access"),
      async () => {
        await api(
          revoke ? "revokeReseller" : global ? "saveResellerDefaults" : "saveReseller",
          {
            Approval: global ? v.Revision : v.Approval,
            Target: owner,
            Rules: rules,
          },
          account,
        );
        if (seq === browseID) $("dialog").close();
        await load();
        notice(
          (revoke
            ? t("reseller_access_revoked")
            : global
              ? t("reseller_defaults_saved")
              : t("reseller_access_saved_for", { account })) +
            " " +
            t("update_the_recovery_vault"),
        );
      },
      "primary",
    );
    const list = el("ul", "grant-review");
    const rights = effective();
    for (const key of Object.keys(rights)) {
      if (global) list.append(el("li", "", resellerLabels[key] + " · " + outcomes[rights[key]]));
      else if (rights[key] === "allow") list.append(el("li", "", resellerLabels[key]));
    }
    modal(
      revoke ? "bin" : "accounts",
      revoke ? t("revoke_reseller_access") : t("review_reseller_permissions"),
      context(),
      ...(revoke
        ? [el("p", "", t("remove_access_for_a_restore_already", { grantedTo: v.GrantedTo }))]
        : [
            el(
              "p",
              "",
              global
                ? t("account_overrides_take_priority_never_suspends")
                : t("will_see_the_accounts_recovery_dates", { owner }),
            ),
            ...(list.children.length ? [list] : [el("p", "muted", t("no_additional_actions"))]),
            security(),
          ]),
      el("p", "", impact),
      div("actions condition-actions", btn(t("back"), show), confirm),
    );
  }
  function show() {
    modal(
      "accounts",
      title,
      context(),
      ...(v.GrantedTo && !v.Active
        ? [el("p", "bad", t("the_previous_grant_for_is_inactive", { grantedTo: v.GrantedTo }))]
        : []),
      ...(!global && !owner
        ? [el("p", "", t("no_reseller_can_be_granted_access"))]
        : [
            el(
              "p",
              "",
              global
                ? t("allow_and_deny_can_be_overridden")
                : v.Active
                  ? t("this_reseller_already_has_access_choose")
                  : t("access_is_off_review_the_permissions"),
            ),
            security(),
            content,
            note,
          ]),
      div(
        "actions condition-actions grant-actions",
        btn(t("cancel"), () => $("dialog").close()),
        ...(v.GrantedTo ? [btn(t("revoke_access"), () => review(true), "link bad")] : []),
        ...(global || owner ? [btn(t("review_permissions"), () => review(false), "primary")] : []),
      ),
    );
  }
  update();
  show();
}
