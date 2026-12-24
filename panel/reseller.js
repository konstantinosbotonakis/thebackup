const resellerSections = [
  [
    "Files and backups",
    {
      backup: "Request a full backup",
      browse: "Browse home files and compare versions",
      copy: "Restore a separate home copy",
      download: "Download home files and archives",
      original: "Restore files in place and undo changes",
    },
  ],
  [
    "Databases",
    {
      mysqlRestore: "Restore MySQL or MariaDB copies",
      mysqlReplace: "Replace MySQL or MariaDB databases and undo",
      mysqlDownload: "Download MySQL or MariaDB dumps",
      mysqlUsers: "Export and restore MySQL or MariaDB users and grants",
      postgresRestore: "Restore PostgreSQL copies",
      postgresReplace: "Replace PostgreSQL databases and undo",
      postgresDownload: "Download PostgreSQL dumps",
      postgresUsers: "Export and restore PostgreSQL users and grants",
    },
  ],
  [
    "Email",
    {
      mail: "Read and recover email messages",
      mailboxes: "Recreate mailboxes and restore quotas",
      mailRestrictions: "Reapply saved mailbox restrictions",
      forwarders: "Restore address forwarders",
      domainForwarders: "Restore domain forwarders",
      defaultAddresses: "Change default email addresses and undo",
      globalFilters: "Restore global email filters and undo",
      mailboxFilters: "Restore mailbox filters and undo",
    },
  ],
  [
    "Account services",
    {
      dns: "Restore DNS records",
      ssl: "Install SSL certificates",
      ftp: "Restore FTP accounts and settings",
      cron: "Read and restore cron jobs",
    },
  ],
];
const resellerLabels = Object.assign({}, ...resellerSections.map(([, labels]) => labels));
const resellerCan = (key) => active?.Role !== "Reseller" || active.Rights?.[key] === true;
const resellerButton = () => btn("Reseller defaults", () => resellerSettings(""), "", "accounts");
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
  const title = global ? "Reseller defaults" : "Reseller access";
  modal(title, el("p", "", "Checking permissions and current ownership…"));
  const { Reseller: v } = await api(global ? "resellerDefaults" : "resellerPermissions", {}, account);
  if (seq !== browseID || !$("dialog").open) return;
  const owner = v.Owner;
  const builtIn = (key) =>
    key === "backup"
      ? global
        ? "Account setting"
        : v.OnDemand
          ? "Allow"
          : "Deny"
      : ["browse", "copy", "download"].includes(key)
        ? "Allow"
        : "Deny";
  const defaultValue = (key) =>
    ({ allow: "Allow", deny: "Deny", never: "Never" })[v.Defaults?.[key]] || builtIn(key);
  const selectors = {},
    results = {};
  const content = div("grant-list grant-private");
  const impact = global
    ? "Changes affect all linked accounts and invalidate previous reseller reviews, download links and waiting jobs."
    : "Changes invalidate this account’s previous reseller reviews, download links and waiting jobs.";
  const context = () =>
    el(
      "p",
      "grant-context grant-private",
      global
        ? "All linked accounts on this server"
        : account + " · " + (owner ? "Current owner " + owner : "No verified reseller owner"),
    );
  const security = () =>
    el(
      "p",
      "muted",
      "Home copies and downloads can include private mail, credentials and keys. Separate service permissions control recovery actions. Only grant access to trusted operators.",
    );
  const note = el("p", "muted");
  note.setAttribute("role", "status");
  const choices = global
    ? { allow: "Allow", deny: "Deny", never: "Never" }
    : { allow: "Allow", deny: "Deny" };
  for (const [heading, labels] of resellerSections) {
    content.append(el("h3", "grant-heading", heading));
    for (const [key, label] of Object.entries(labels)) {
      const select = el("select", "");
      select.setAttribute("aria-label", label);
      select.append(new Option(global ? "Built-in · " + builtIn(key) : "Inherit · " + defaultValue(key), ""));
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
  function effective() {
    const rules = {};
    for (const [key, select] of Object.entries(selectors)) {
      const value = select.value;
      rules[key] = choices[value] || (global ? builtIn(key) : defaultValue(key));
    }
    if (rules.browse !== "Allow")
      for (const key of ["copy", "download", "original"])
        if (rules[key] === "Allow") rules[key] = "Needs browsing";
    for (const engine of ["mysql", "postgres"])
      if (rules[engine + "Restore"] !== "Allow" && rules[engine + "Replace"] === "Allow")
        rules[engine + "Replace"] = "Needs copy restore";
    if (rules.mailboxes !== "Allow" && rules.mailRestrictions === "Allow")
      rules.mailRestrictions = "Needs mailbox settings";
    return rules;
  }
  function update() {
    const rules = effective();
    for (const [key, value] of Object.entries(rules)) {
      results[key].textContent =
        {
          Allow: "Allowed",
          Deny: "Denied",
          Never: "Never · locked",
          "Account setting": "Follows on-demand setting",
        }[value] || value;
      if (!global && v.Active && value === "Never" && v.Overrides?.[key]) {
        results[key].textContent += " · " + choices[v.Overrides[key]] + " suspended";
      }
      results[key].className = value === "Allow" ? "ok" : value === "Never" ? "bad" : "muted";
    }
    note.textContent =
      Object.values(rules).filter((v) => v === "Allow").length +
      " allowed · " +
      Object.keys(rules).length +
      " permissions";
  }
  function review(revoke) {
    const rules = Object.fromEntries(
      Object.entries(selectors)
        .filter(([, s]) => s.value && !s.disabled)
        .map(([k, s]) => [k, s.value]),
    );
    const confirm = btn(
      revoke ? "Revoke access" : global ? "Apply defaults" : v.Active ? "Save permissions" : "Grant access",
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
        $("dialog").close();
        await load();
        notice(
          (revoke
            ? "Reseller access revoked."
            : global
              ? "Reseller defaults saved."
              : "Reseller access saved for " + account + ".") + " Update the recovery vault.",
        );
      },
      "primary",
    );
    const list = el("ul", "grant-review");
    const rights = effective();
    for (const key of Object.keys(rights)) {
      if (global) list.append(el("li", "", resellerLabels[key] + " · " + rights[key]));
      else if (rights[key] === "Allow") list.append(el("li", "", resellerLabels[key]));
    }
    modal(
      revoke ? "Revoke reseller access?" : "Review reseller permissions",
      context(),
      ...(revoke
        ? [
            el(
              "p",
              "",
              "Remove access for " + v.GrantedTo + ". A restore already applying changes may finish.",
            ),
          ]
        : [
            el(
              "p",
              "",
              global
                ? "Account overrides take priority. Never suspends them. Removing Never reactivates any saved overrides."
                : owner +
                    " will see the account’s recovery dates, sizes and activity. The following actions will also be available.",
            ),
            ...(list.children.length ? [list] : [el("p", "muted", "No additional actions.")]),
            security(),
          ]),
      el("p", "", impact),
      div("actions condition-actions", btn("Back", show), confirm),
    );
  }
  function show() {
    modal(
      title,
      context(),
      ...(v.GrantedTo && !v.Active
        ? [
            el(
              "p",
              "bad",
              "The previous grant for " +
                v.GrantedTo +
                " is inactive. A new owner starts with the server defaults.",
            ),
          ]
        : []),
      ...(!global && !owner
        ? [
            el(
              "p",
              "",
              "No reseller can be granted access until cPanel confirms both the account and its owner.",
            ),
          ]
        : [
            el(
              "p",
              "",
              global
                ? "Allow and Deny can be overridden for a linked account. Never cannot be overridden. These rules do not link new accounts."
                : v.Active
                  ? "This reseller already has access. Choose Inherit to follow the server default."
                  : "Access is off. Review the permissions before linking this reseller.",
            ),
            security(),
            content,
            note,
          ]),
      div(
        "actions condition-actions grant-actions",
        btn("Cancel", () => $("dialog").close()),
        ...(v.GrantedTo ? [btn("Revoke access", () => review(true), "link bad")] : []),
        ...(global || owner ? [btn("Review permissions", () => review(false), "primary")] : []),
      ),
    );
  }
  update();
  show();
}
