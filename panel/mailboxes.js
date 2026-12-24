function mailboxLimits(box) {
  const limits = [];
  if (box.Login) limits.push("Sign-in suspended");
  if (box.Incoming) limits.push("Incoming mail blocked");
  if (box.Outgoing) limits.push("Outgoing mail blocked");
  if (box.Held) limits.push("Outgoing mail held");
  return limits.join(" · ") || "No mail restrictions";
}

async function mailboxSettings(point) {
  const seq = ++browseID;
  modal("Mailbox settings", el("p", "", "Checking addresses and quotas…"));
  const account = active.Name;
  const fetchPage = async (Search, Cursor) =>
    (await api("mailboxReview", { ID: point.ID, Paged: true, Search, Cursor }, account)).Mailbox;
  const first = await fetchPage("", 0);
  if (seq !== browseID || !$("dialog").open) return;
  const items = first.Accounts || [];
  const paged = first.Total > items.length;
  const context = () => el("p", "ftp-context mailbox-private", active.Name + " · " + when(point.Time));
  if (!items.length) {
    modal("Mailbox settings", context(), el("p", "", "This backup contains no individual email accounts."));
    return;
  }
  const query = el("input", "");
  query.type = "search";
  query.maxLength = 254;
  query.placeholder = "Find an email address";
  query.setAttribute("aria-label", query.placeholder);
  const list = div("ftp-list");
  const count = el("span", "muted");
  count.setAttribute("role", "status");
  const quota = (n) => (n === 0 ? "Unlimited" : n.toLocaleString() + " MiB");
  let start = 0,
    page = first,
    pending,
    reading = false,
    debounce;
  const previous = btn("Previous", () => {
    requestPage(Math.max(0, start - items.length));
  });
  const next = btn("Next", () => {
    requestPage(start + items.length);
  });
  const controls = div("mailbox-pages", previous, next);
  const term = () => query.value.trim().toLowerCase();
  const open = () => seq === browseID && active?.Name === account && query.isConnected && $("dialog").open;

  async function requestPage(offset) {
    pending = { offset, search: term() };
    if (reading) return;
    reading = true;
    try {
      while (pending && open()) {
        const job = pending;
        pending = null;
        controls.inert = list.inert = true;
        previous.disabled = next.disabled = true;
        count.textContent = "Checking…";
        const data = await fetchPage(job.search, job.offset);
        if (!open() || pending || job.search !== term()) continue;
        page = data;
        start = job.offset;
        draw();
        list.scrollTop = 0;
        if (document.activeElement !== query) {
          list.tabIndex = -1;
          list.focus();
        }
      }
    } catch (error) {
      if (open()) report(error);
    } finally {
      reading = false;
    }
  }
  function draw() {
    const search = term();
    const matches = paged
      ? page.Accounts || []
      : items.filter((entry) => entry.Saved.Address.includes(search));
    const rows = document.createDocumentFragment();
    for (const entry of matches) {
      const { Saved, Current, Issue, Restrictions, Revision } = entry;
      const details = div(
        "grow ftp-context",
        el("strong", "", Saved.Address),
        el(
          "small",
          "",
          (Current ? quota(Current.QuotaMB) + " now" : "Address missing") +
            " · " +
            quota(Saved.QuotaMB) +
            " saved",
        ),
        el("small", "", (Current ? "Now · " : "Saved · ") + mailboxLimits(Current || Saved)),
        ...(Current && mailboxLimits(Current) !== mailboxLimits(Saved)
          ? [el("small", "", "Saved · " + mailboxLimits(Saved))]
          : []),
        ...(Restrictions?.Pending ? [el("small", "bad", "Temporary delivery block active")] : []),
        ...(Issue ? [el("small", "", Issue)] : []),
      );
      const row = div("row", details);
      const actions = div("mailbox-actions");
      const action = (label, run) => {
        const button = btn(label, run);
        button.setAttribute("aria-label", label + " · " + Saved.Address);
        actions.append(button);
      };
      if (Revision) action(Current ? "Review quota" : "Review creation", () => confirm(entry));
      if (Restrictions)
        action(Current ? "Review restrictions" : "Review creation", () => confirmRestrictions(entry));
      if (actions.childElementCount) row.append(actions);
      rows.append(row);
    }
    const total = paged ? page.Total : matches.length;
    count.textContent = matches.length
      ? start + 1 + "–" + (start + matches.length) + " of " + total
      : "0 matches";
    if (!matches.length) rows.append(el("p", "muted", "No address matches this search."));
    controls.hidden = !paged || total <= items.length;
    previous.disabled = start === 0;
    next.disabled = start + matches.length >= total;
    controls.inert = list.inert = false;
    list.replaceChildren(rows);
  }
  function show() {
    modal(
      "Mailbox settings",
      context(),
      el(
        "p",
        "",
        (isAdmin() || state.MailboxRestrictions
          ? "Review quotas and restrictions separately."
          : "Recreate a missing address or restore its quota.") + " Choose Email to recover messages.",
      ),
      div("ftp-search mailbox-search", query, count),
      list,
      controls,
    );
    draw();
  }
  function confirmRestrictions({ Saved, Current, Restrictions }) {
    const { After, Revision, Guarded, Pending } = Restrictions;
    const describe = (box) => [
      box.Login ? "Suspended" : "Allowed",
      box.Incoming ? "Blocked" : "Allowed",
      box.Held ? (box.Outgoing ? "Blocked and held" : "Held") : box.Outgoing ? "Blocked" : "Allowed",
      quota(box.QuotaMB),
    ];
    const before = Current ? describe(Current) : ["—", "—", "—", "—"];
    const after = describe(After);
    const table = el(
      "table",
      "mailbox-rules",
      el("caption", "", Current ? "Mailbox access" : "This address is missing"),
      el(
        "thead",
        "",
        el("tr", "", ...["Setting", "Now", "After restore"].map((label) => el("th", "", label))),
      ),
      el(
        "tbody",
        "",
        ...["Sign-in", "Incoming", "Outgoing", "Quota"].map((label, i) => {
          const title = el("th", "", label);
          title.scope = "row";
          return el(
            "tr",
            "",
            title,
            el("td", "", before[i]),
            el("td", before[i] === after[i] ? "" : "changed", after[i]),
          );
        }),
      ),
    );
    const ack = el("input", "");
    ack.type = "checkbox";
    const apply = btn(
      Current ? "Apply restrictions" : "Recreate mailbox",
      () =>
        submit("restoreMailbox", {
          ID: point.ID,
          Target: Saved.Address,
          Mailbox: { Revision, Confirm: true, Restrictions: true },
        }),
      "primary",
    );
    apply.disabled = true;
    ack.onchange = () => {
      apply.disabled = !ack.checked;
    };
    modal(
      Current ? "Restore restrictions?" : "Recreate restricted mailbox?",
      el("p", "ftp-context mailbox-private", Saved.Address),
      table,
      ...(Guarded
        ? [
            el(
              "p",
              "",
              Pending
                ? "Delivery is temporarily blocked. TheBackup will remove its block only after verifying the incoming restriction in cPanel."
                : "TheBackup checks that Exim defers delivery before creating the address. If verification fails after creation, delivery stays blocked for review.",
            ),
          ]
        : []),
      el(
        "p",
        "",
        Current
          ? "The current password, quota and restrictions stay in place. Held messages stay queued."
          : "TheBackup creates an empty mailbox with a random password, then applies the restrictions in cPanel. No welcome email is sent." +
              (After.Incoming ? "" : " New mail can arrive immediately."),
      ),
      ...(Current && (Saved.Outgoing !== After.Outgoing || Saved.Held !== After.Held)
        ? [
            el(
              "p",
              "",
              "The current outgoing mail policy takes priority. This change will not release queued mail.",
            ),
          ]
        : []),
      ...(After.Held && !Current?.Held
        ? [el("p", "", "Exim holds outgoing mail for remote delivery. Local deliveries are unaffected.")]
        : []),
      el(
        "p",
        "muted",
        "Review any incomplete change in cPanel → Email Accounts. Use cPanel to lift restrictions.",
      ),
      el(
        "label",
        "restore-option ftp-check",
        ack,
        Current
          ? "I approve these access restrictions."
          : "I approve creating this address with these restrictions.",
      ),
      div("actions ftp-actions", btn("Go back", show), apply),
    );
  }

  function confirm({ Saved, Current, Revision }) {
    const create = !Current;
    const ack = el("input", "");
    ack.type = "checkbox";
    const save = btn(
      create ? "Recreate mailbox" : "Restore quota",
      () =>
        submit("restoreMailbox", {
          ID: point.ID,
          Target: Saved.Address,
          Mailbox: { Revision, Confirm: true },
        }),
      "primary",
      "mail",
    );
    save.disabled = true;
    ack.onchange = () => {
      save.disabled = !ack.checked;
    };
    modal(
      create ? "Recreate mailbox?" : "Restore mailbox quota?",
      el("p", "ftp-context mailbox-private", Saved.Address),
      div(
        "ftp-compare",
        div(
          "ftp-column",
          el("small", "", "Current"),
          el("strong", "", create ? "Address missing" : quota(Current.QuotaMB)),
        ),
        div("ftp-column", el("small", "", "After restore"), el("strong", "", quota(Saved.QuotaMB))),
      ),
      el("p", "", mailboxLimits(Current || Saved)),
      el(
        "p",
        "",
        create
          ? "This address can receive new mail immediately. Set a new password in cPanel → Email Accounts. TheBackup sends no welcome email."
          : "The current password, restrictions and messages stay in place.",
      ),
      el(
        "p",
        "muted",
        create
          ? "This creates an empty mailbox. To remove it, use Email Accounts in cPanel."
          : "You can undo this change in Activity for up to 24 hours if the mailbox settings stay the same.",
      ),
      el(
        "label",
        "restore-option ftp-check",
        ack,
        create ? "I approve creating this address." : "I approve this quota change.",
      ),
      div("actions ftp-actions", btn("Go back", show), save),
    );
  }
  query.oninput = () => {
    if (!paged) {
      draw();
      list.scrollTop = 0;
      return;
    }
    clearTimeout(debounce);
    controls.inert = list.inert = true;
    previous.disabled = next.disabled = true;
    count.textContent = "Searching…";
    debounce = setTimeout(() => {
      if (open()) requestPage(0);
    }, 350);
  };
  show();
}

async function prepareRecreated(job) {
  const seq = ++browseID;
  modal("Recover messages", el("p", "", "Checking this backup for messages…"));
  const { Mailboxes = [] } = await api("mailboxes", { ID: job.Point });
  if (seq !== browseID || !$("dialog").open) return;
  if (!Mailboxes.includes(job.Target)) {
    modal("Recover messages", el("p", "", "This backup has no mail folder for this address."));
    return;
  }
  const [user, domain] = job.Target.split("@");
  return submit("prepareMail", { ID: job.Point, Path: "homedir/mail/" + domain + "/" + user });
}

function mailboxResult(job) {
  if (job.State !== "Completed") return el("small", "", job.Target);
  return el(
    "small",
    job.MailboxCreated ? "ftp-reset" : "ok",
    job.Target +
      " · " +
      (job.RestrictionsApplied
        ? job.MailboxCreated
          ? "Address, quota and restrictions verified. Manage access in cPanel → Email Accounts."
          : "Restrictions verified. Existing access limits kept."
        : job.MailboxCreated
          ? "Address and quota verified. Set a new password in cPanel → Email Accounts."
          : "Quota verified.") +
      (job.CanUndo ? " Undo until " + when(new Date(Date.parse(job.Finished) + 86400000).toISOString()) : ""),
  );
}

function undoMailbox(job) {
  modal(
    "Undo quota change?",
    el("p", "ftp-context mailbox-private", job.Target + " · " + when(job.Finished)),
    el(
      "p",
      "",
      "Restore the previous quota. Undo stops if the settings have changed or the mailbox now needs more space.",
    ),
    div(
      "actions ftp-actions",
      btn("Cancel", () => $("dialog").close()),
      btn("Undo quota change", () => submit("undoMailbox", { ID: job.ID }), "primary", "history"),
    ),
  );
}
