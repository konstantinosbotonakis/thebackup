const noticeTitles = { Agreement: t("user_agreement"), Policy: t("privacy_policy") };
const noticeText = (policy, key, heading = "h3") =>
  div("condition-sample", el(heading, "", noticeTitles[key]), el("p", "condition-text", policy[key]));
const noticesButton = () => btn(t("user_notices"), manageNotices, "", "lock");

async function manageNotices() {
  const seq = ++browseID;
  modal("lock", t("user_notices"), el("p", "", t("loading_notices")));
  const { Privacy } = await api("privacy");
  if (seq !== browseID || !$("dialog").open) return;
  const editor = div("notices-private");
  const fields = {},
    counts = {};
  const review = btn(t("review_changes"), preview, "primary");
  for (const [key, title] of Object.entries(noticeTitles)) {
    const input = el("textarea", "");
    input.value = Privacy[key];
    input.setAttribute("aria-label", title);
    input.oninput = update;
    const count = el("small", "muted");
    count.id = "notice-" + key;
    input.setAttribute("aria-describedby", count.id);
    fields[key] = input;
    counts[key] = count;
    editor.append(el("label", "condition-editor", title, input, count));
  }
  function value(key) {
    return fields[key].value.trim();
  }
  function update() {
    let valid = true,
      changed = false;
    for (const key of Object.keys(fields)) {
      const size = new TextEncoder().encode(value(key)).length;
      const bad = size > 6000 || /[\p{Cf}\u0000-\u0009\u000b-\u001f\u007f-\u009f\ufffd]/u.test(value(key));
      fields[key].setAttribute("aria-invalid", String(bad));
      counts[key].className = bad ? "bad" : "muted";
      counts[key].textContent = bad
        ? size > 6000
          ? t("shorten_this_notice_to_6_000")
          : t("remove_control_or_hidden_formatting_characters")
        : size
          ? t("of_6_000_bytes", { size })
          : t("off") + " · " + t("leave_blank_to_hide_this_notice");
      if (bad) valid = false;
      if (value(key) !== Privacy[key]) changed = true;
    }
    review.disabled = !valid || !changed;
  }
  function show() {
    modal(
      "lock",
      t("user_notices"),
      el("p", "", t("all_cpanel_users_and_resellers_on")),
      editor,
      div(
        "actions condition-actions",
        btn(t("cancel"), () => $("dialog").close()),
        review,
      ),
    );
  }
  function preview() {
    const Notices = { Agreement: value("Agreement"), Policy: value("Policy"), Revision: Privacy.Revision };
    const items = Object.keys(fields).filter((key) => Notices[key]);
    const save = btn(
      items.length ? t("save_notices") : t("turn_off_notices"),
      async () => {
        await api("savePrivacy", { Notices });
        // Somebody can have closed this window and opened another one.
        if (seq === browseID) $("dialog").close();
        notice(t("user_notices_saved_update_the_recovery"));
      },
      "primary",
    );
    modal(
      "lock",
      t("review_user_notices"),
      el(
        "p",
        "",
        items.length
          ? t("users_must_acknowledge_these_notices_again")
          : t("no_acknowledgement_will_be_required_for"),
      ),
      div("notices-private", ...items.map((key) => noticeText(Notices, key))),
      div("actions condition-actions", btn(t("back"), show), save),
    );
  }
  update();
  show();
}

async function viewNotices() {
  const seq = ++browseID;
  modal("lock", t("privacy_and_terms"), el("p", "", t("loading_notices")));
  const { Privacy: p } = await api("privacy");
  if (seq !== browseID || !$("dialog").open) return;
  if (!p.AcceptedAt) return requestNotices(p);
  modal(
    "lock",
    t("privacy_and_terms"),
    el("p", "", t("acknowledged", { date: when(p.AcceptedAt) })),
    div(
      "notices-private",
      ...Object.keys(noticeTitles)
        .filter((k) => p[k])
        .map((k) => noticeText(p, k)),
    ),
    div(
      "actions",
      btn(t("done"), () => $("dialog").close()),
    ),
  );
}

function requestNotices(p) {
  clearAccount();
  if (sessionToken) $("security").append(btn(t("lock"), lockPanel, "", "lock"));
  notice();
  document.title = t("privacy_and_terms") + " · TheBackup";
  $("view").inert = false;
  $("nav").inert = false;
  $("view").setAttribute("aria-busy", "false");
  const title = el("h1", "", t("privacy_and_terms"));
  title.tabIndex = -1;
  const article = el(
    "article",
    "panel notice-review",
    title,
    el("p", "", t("your_hosting_provider_requires_acknowledgement_before")),
  );
  const checked = {};
  const accept = btn(
    t("continue_to_backups"),
    async () => {
      await api("acceptPrivacy", {
        Approval: p.Approval,
        Agree: !!checked.Agreement?.checked,
        AcknowledgePolicy: !!checked.Policy?.checked,
      });
      await load();
    },
    "primary",
  );
  accept.disabled = true;
  for (const key of Object.keys(noticeTitles)) {
    if (!p[key]) continue;
    const input = el("input", "");
    input.type = "checkbox";
    checked[key] = input;
    input.onchange = () => {
      accept.disabled = !Object.values(checked).every((box) => box.checked);
    };
    article.append(
      noticeText(p, key, "h2"),
      el(
        "label",
        "condition-check",
        input,
        key === "Policy" ? t("i_acknowledge_the_privacy_policy") : t("i_accept_the_user_agreement"),
      ),
    );
  }
  article.append(
    div(
      "actions",
      btn(t("decline"), () => {
        $("view").replaceChildren();
        empty(t("backups_are_locked"), t("no_acknowledgement_was_saved_you_can"));
        const again = btn(t("review_notices"), () => load());
        $("view").querySelector(".empty").append(again);
        again.focus();
      }),
      accept,
    ),
  );
  $("view").replaceChildren(article);
  title.focus();
}
