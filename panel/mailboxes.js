function mailboxLimits(box) {
  const limits = [];
  if (box.Login) limits.push(t("sign_in_suspended"));
  if (box.Incoming) limits.push(t("incoming_mail_blocked"));
  if (box.Outgoing) limits.push(t("outgoing_mail_blocked"));
  if (box.Held) limits.push(t("outgoing_mail_held"));
  return limits.join(" · ") || t("no_mail_restrictions");
}

async function mailboxSettings(point) {
  const seq = ++browseID;
  modal("mail", t("mailbox_settings"), el("p", "", t("checking_addresses_and_quotas")));
  const account = active.Name;
  const fetchPage = async (Search, Cursor) =>
    (await api("mailboxReview", { ID: point.ID, Paged: true, Search, Cursor }, account)).Mailbox;
  const first = await fetchPage("", 0);
  if (seq !== browseID || !$("dialog").open) return;
  const items = first.Accounts || [];
  const paged = first.Total > items.length;
  const context = () =>
    el("p", "ftp-context mailbox-private modal-note", active.Name + " · " + when(point.Time));
  if (!items.length) {
    modal(
      "mail",
      t("mailbox_settings"),
      context(),
      el("p", "", t("this_backup_contains_no_individual_email")),
    );
    return;
  }
  const query = el("input", "");
  query.type = "search";
  query.maxLength = 254;
  query.placeholder = t("find_an_email_address");
  query.setAttribute("aria-label", query.placeholder);
  const list = div("ftp-list");
  const count = el("span", "muted");
  count.setAttribute("role", "status");
  const quota = (n) => (n === 0 ? t("unlimited") : t("mib", { n }));
  let start = 0,
    page = first,
    pending,
    reading = false,
    debounce;
  const previous = btn(t("previous"), () => {
    requestPage(Math.max(0, start - items.length));
  });
  const next = btn(t("next"), () => {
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
        // The error of an earlier search says nothing about this one.
        $("body").querySelector(".window-problem")?.remove();
        controls.inert = list.inert = true;
        previous.disabled = next.disabled = true;
        count.textContent = t("checking");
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
      if (!open()) return;
      draw();
      report(error);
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
          (Current ? t("now", { quota: quota(Current.QuotaMB) }) : t("address_missing")) +
            " · " +
            t("saved", { quota: quota(Saved.QuotaMB) }),
        ),
        el(
          "small",
          "",
          (Current ? t("now_2") + " · " : t("saved_2") + " · ") + mailboxLimits(Current || Saved),
        ),
        ...(Current && mailboxLimits(Current) !== mailboxLimits(Saved)
          ? [el("small", "", t("saved_2") + " · " + mailboxLimits(Saved))]
          : []),
        ...(Restrictions?.Pending ? [el("small", "bad", t("temporary_delivery_block_active"))] : []),
        ...(Issue ? [el("small", "", said(Issue))] : []),
      );
      const row = div("row", details);
      const actions = div("mailbox-actions");
      const action = (label, run) => {
        const button = btn(label, run);
        button.setAttribute("aria-label", label + " · " + Saved.Address);
        actions.append(button);
      };
      if (Revision) action(Current ? t("review_quota") : t("review_creation"), () => confirm(entry));
      if (Restrictions)
        action(Current ? t("review_restrictions") : t("review_creation"), () => confirmRestrictions(entry));
      if (actions.childElementCount) row.append(actions);
      rows.append(row);
    }
    const total = paged ? page.Total : matches.length;
    count.textContent = matches.length
      ? t("of_2", { count: start + 1, count2: start + matches.length, total })
      : t("0_matches");
    if (!matches.length) rows.append(el("p", "muted", t("no_address_matches_this_search")));
    controls.hidden = !paged || total <= items.length;
    previous.disabled = start === 0;
    next.disabled = start + matches.length >= total;
    controls.inert = list.inert = false;
    list.replaceChildren(rows);
  }
  function show() {
    modal(
      "mail",
      t("mailbox_settings"),
      context(),
      el(
        "p",
        "",
        (isAdmin() || state.MailboxRestrictions
          ? t("review_quotas_and_restrictions_separately")
          : t("recreate_a_missing_address_or_restore")) +
          " " +
          t("choose_email_to_recover_messages"),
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
      box.Login ? t("suspended") : t("allowed"),
      box.Incoming ? t("blocked") : t("allowed"),
      box.Held
        ? box.Outgoing
          ? t("blocked_and_held")
          : t("held")
        : box.Outgoing
          ? t("blocked")
          : t("allowed"),
      quota(box.QuotaMB),
    ];
    const before = Current ? describe(Current) : ["—", "—", "—", "—"];
    const after = describe(After);
    const table = el(
      "table",
      "mailbox-rules",
      el("caption", "", Current ? t("mailbox_access") : t("this_address_is_missing")),
      el(
        "thead",
        "",
        el("tr", "", ...[t("setting"), t("now_2"), t("after_restore")].map((label) => el("th", "", label))),
      ),
      el(
        "tbody",
        "",
        ...[t("sign_in"), t("incoming"), t("outgoing"), t("quota")].map((label, i) => {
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
      Current ? t("apply_restrictions") : t("recreate_mailbox"),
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
      "mail",
      Current ? t("restore_restrictions") : t("recreate_restricted_mailbox"),
      el("p", "ftp-context mailbox-private modal-note", Saved.Address),
      table,
      ...(Guarded
        ? [
            el(
              "p",
              "",
              Pending
                ? t("delivery_is_temporarily_blocked_thebackup_will")
                : t("thebackup_checks_that_exim_defers_delivery"),
            ),
          ]
        : []),
      el(
        "p",
        "",
        Current
          ? t("the_current_password_quota_and_restrictions")
          : t("thebackup_creates_an_empty_mailbox_with") +
              (After.Incoming ? "" : " " + t("new_mail_can_arrive_immediately")),
      ),
      ...(Current && (Saved.Outgoing !== After.Outgoing || Saved.Held !== After.Held)
        ? [el("p", "", t("the_current_outgoing_mail_policy_takes"))]
        : []),
      ...(After.Held && !Current?.Held ? [el("p", "", t("exim_holds_outgoing_mail_for_remote"))] : []),
      el("p", "muted", t("review_any_incomplete_change_in_cpanel")),
      el(
        "label",
        "restore-option ftp-check",
        ack,
        Current ? t("i_approve_these_access_restrictions") : t("i_approve_creating_this_address_with"),
      ),
      div("actions ftp-actions", btn(t("go_back"), show), apply),
    );
  }

  function confirm({ Saved, Current, Revision }) {
    const create = !Current;
    const ack = el("input", "");
    ack.type = "checkbox";
    const save = btn(
      create ? t("recreate_mailbox") : t("restore_quota"),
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
      "mail",
      create ? t("recreate_mailbox_2") : t("restore_mailbox_quota"),
      el("p", "ftp-context mailbox-private modal-note", Saved.Address),
      div(
        "ftp-compare",
        div(
          "ftp-column",
          el("small", "", t("current")),
          el("strong", "", create ? t("address_missing") : quota(Current.QuotaMB)),
        ),
        div("ftp-column", el("small", "", t("after_restore")), el("strong", "", quota(Saved.QuotaMB))),
      ),
      el("p", "", mailboxLimits(Current || Saved)),
      el(
        "p",
        "",
        create ? t("this_address_can_receive_new_mail") : t("the_current_password_restrictions_and_messages"),
      ),
      el("p", "muted", create ? t("this_creates_an_empty_mailbox_to") : t("you_can_undo_this_change_in")),
      el(
        "label",
        "restore-option ftp-check",
        ack,
        create ? t("i_approve_creating_this_address") : t("i_approve_this_quota_change"),
      ),
      div("actions ftp-actions", btn(t("go_back"), show), save),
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
    count.textContent = t("searching");
    debounce = setTimeout(() => {
      if (open()) requestPage(0);
    }, 350);
  };
  show();
}

async function prepareRecreated(job) {
  const seq = ++browseID;
  modal("mail", t("recover_messages"), el("p", "", t("checking_this_backup_for_messages")));
  const { Mailboxes = [] } = await api("mailboxes", { ID: job.Point });
  if (seq !== browseID || !$("dialog").open) return;
  if (!Mailboxes.includes(job.Target)) {
    modal("mail", t("recover_messages"), el("p", "", t("this_backup_has_no_mail_folder")));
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
          ? t("address_quota_and_restrictions_verified_manage")
          : t("restrictions_verified_existing_access_limits_kept")
        : job.MailboxCreated
          ? t("address_and_quota_verified_set_a")
          : t("quota_verified")) +
      (job.CanUndo
        ? " " + t("undo_until", { date: when(new Date(Date.parse(job.Finished) + 86400000).toISOString()) })
        : ""),
  );
}

function undoMailbox(job) {
  modal(
    "history",
    t("undo_quota_change_2"),
    el("p", "ftp-context mailbox-private modal-note", job.Target + " · " + when(job.Finished)),
    el("p", "", t("restore_the_previous_quota_undo_stops")),
    div(
      "actions ftp-actions",
      btn(t("cancel"), () => $("dialog").close()),
      btn(t("undo_quota_change"), () => submit("undoMailbox", { ID: job.ID }), "primary", "history"),
    ),
  );
}
