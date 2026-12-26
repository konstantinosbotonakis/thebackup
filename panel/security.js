// Verification lives only in this page. No tokens in URLs, cookies or storage.
// The clock of this computer can be wrong. So the page counts the minutes since
// the code was accepted and never compares its clock with that of the server.
let verifiedAt = 0;
const setupMinutes = 10,
  proofMinutes = 5;
const timeLeft = (minutes) => Math.max(0, verifiedAt + minutes * 60000 - Date.now());
function rememberSession(v, justVerified = false) {
  clearTimeout(sessionTimer);
  sessionToken = v?.Session || "";
  if (!sessionToken) return;
  if (justVerified) verifiedAt = Date.now();
  sessionTimer = setTimeout(() => lockPanel().catch(report), timeLeft(v.Minutes));
}

async function lockPanel() {
  const request = api("mfaLock").catch(() => {});
  rememberSession();
  clearAccount();
  notice();
  await request;
  await load();
}

function securityControls(enabled) {
  const bar = $("security");
  bar.replaceChildren();
  if (enabled || !active || isAdmin()) bar.append(btn(t("security"), showSecurity, "link", "lock"));
  if (sessionToken) bar.append(btn(t("lock"), lockPanel));
}

function authPage(title, actor, ...body) {
  clearAccount();
  notice();
  document.title = title + " · TheBackup";
  $("view").inert = $("nav").inert = false;
  $("view").setAttribute("aria-busy", "false");
  const heading = el("h1", "", title);
  heading.tabIndex = -1;
  $("view").replaceChildren(
    el("article", "panel factor-page", div("factor-actor", icon("lock"), actor), heading, ...body),
  );
  heading.focus();
}

function codeEntry(label, action, numeric, run) {
  const input = el("input", "");
  input.type = "password";
  input.setAttribute("aria-describedby", "verification-error");
  input.inputMode = numeric ? "numeric" : "text";
  input.autocomplete = "one-time-code";
  input.maxLength = numeric ? 7 : 40;
  input.spellcheck = false;
  input.required = true;
  const error = el("p", "bad");
  error.id = "verification-error";
  error.setAttribute("role", "alert");
  const submit = btn(
    action,
    async () => {
      // Authenticator apps show the digits in two groups.
      const value = input.value.replace(/\s/g, "");
      if (!value || (numeric && !/^[0-9]{6}$/.test(value))) {
        error.textContent = numeric ? t("enter_six_digits") : t("enter_your_code");
        input.focus();
        return;
      }
      input.value = "";
      error.textContent = "";
      try {
        await run(value);
      } catch (e) {
        if (e.locked || !input.isConnected) return;
        if (e.privacy) return requestNotices(e.privacy);
        error.textContent = e.message;
        input.focus();
      }
    },
    "primary",
  );
  input.onkeydown = (e) => {
    if (e.key === "Enter") {
      e.preventDefault();
      submit.click();
    }
  };
  return div("factor-entry", el("label", "", label, input), error, submit);
}

function requestFactor(v, alternate) {
  rememberSession();
  // The page sends several requests at once and each of them can ask for the
  // code. A later one must not take away what somebody is typing.
  const field = $("view").querySelector(".factor-entry input");
  if (alternate === undefined && field && (field.value || field === document.activeElement)) return;
  if (v.Enrolled) {
    const title = v.Verified ? t("verify_again") : t("verify_your_identity");
    authPage(
      title,
      v.Actor,
      el(
        "p",
        "",
        alternate ? t("enter_one_unused_recovery_code_this") : t("open_your_authenticator_app_and_enter"),
      ),
      codeEntry(
        alternate ? t("recovery_code") : t("six_digit_code"),
        t("verify"),
        !alternate,
        async (Code) => {
          const { Security } = await api("mfaUnlock", { Auth: { Code } });
          rememberSession(Security, true);
          await load();
          // Somebody was on the way to the security settings.
          if (v.Verified || v.Mode === "off") notice(t("verified_open_security_again_to_continue"));
        },
      ),
      btn(
        alternate ? t("use_authenticator_app") : t("use_a_recovery_code"),
        () => requestFactor(v, !alternate),
        "link",
      ),
      // Only the security settings asked. The backups are open without a code.
      ...(v.Mode === "off" ? [btn(t("continue_to_backups"), () => load(), "link")] : []),
      el(
        "p",
        "muted",
        v.Admin ? t("lost_your_device_and_codes_use") : t("lost_your_device_and_codes_contact"),
      ),
    );
  } else if (v.Admin) {
    authPage(
      t("set_up_your_authenticator"),
      v.Actor,
      el("p", "", t("this_server_requires_a_new_administrator")),
      btn(t("start_setup"), () => beginFactor(""), "primary"),
    );
  } else {
    authPage(t("set_up_two_step_verification"), v.Actor, inviteHelp(), inviteField());
  }
}

const inviteHelp = () => el("p", "", t("ask_the_whm_administrator_for_a"));
const inviteField = () => codeEntry(t("setup_code"), t("continue"), false, beginFactor);

async function beginFactor(Code) {
  const { Security: v } = await api("mfaBegin", { Auth: { Code } });
  const qr = el("img", "");
  qr.alt = t("scan_with_your_authenticator_app_or");
  qr.src = "data:image/png;base64," + v.QR;
  const manual = el(
    "details",
    "",
    el("summary", "", t("enter_the_key_manually")),
    el("code", "factor-secret", v.SetupKey),
  );
  const node = div(
    "factor-setup",
    qr,
    div(
      "",
      el("p", "", t("scan_the_qr_code_with_your")),
      manual,
      el("p", "muted", t("finish_by", { date: when(v.Deadline) })),
    ),
  );
  authPage(
    t("connect_an_authenticator"),
    v.Actor,
    node,
    codeEntry(t("six_digit_code"), t("confirm_setup"), true, async (code) => {
      const { Security } = await api("mfaConfirm", { Auth: { Ticket: v.Ticket, Code: code } });
      rememberSession(Security, true);
      recoveryCodes(Security);
    }),
    btn(
      t("cancel_setup"),
      async () => {
        node.replaceChildren();
        await api("mfaCancel", { Auth: { Ticket: v.Ticket } });
        await load();
      },
      "link",
    ),
  );
  // A new device has to follow while the last code still counts.
  setTimeout(
    () => {
      if (!node.isConnected) return;
      node.replaceChildren();
      // Say it on the page that follows, because this one is gone at once.
      const over = () => notice(t("setup_expired_refresh_and_start_again"), true);
      load().then(over, (error) => (error.locked ? over() : report(error)));
    },
    v.Enrolled ? timeLeft(proofMinutes) : setupMinutes * 60000,
  );
}

function recoveryCodes(v) {
  const saved = el("input", "");
  saved.type = "checkbox";
  const done = btn(t("continue_to_backups"), () => load(), "primary");
  done.disabled = true;
  saved.onchange = () => {
    done.disabled = !saved.checked;
  };
  authPage(
    t("save_your_recovery_codes"),
    v.Actor,
    el("p", "", t("each_code_works_once_in_place")),
    div("factor-codes", ...v.BackupCodes.map((code) => el("code", "", code))),
    el("label", "condition-check", saved, t("i_saved_my_recovery_codes")),
    done,
  );
}

async function showSecurity() {
  const seq = ++browseID;
  modal("lock", t("two_step_verification"), el("p", "", t("checking")));
  const { Security: v } = await api("mfaStatus");
  if (seq !== browseID || !$("dialog").open) return;
  if (v.Admin && v.Enrolled && !v.Verified) return requestFactor(v);
  const actions = [];
  const settings = [];
  if (v.Admin && v.Verified) {
    settings.push(btn(t("server_settings"), () => factorSettings(v), "", "policy"));
    if (v.Mode !== "off") settings.push(btn(t("manage_users"), manageFactors, "", "accounts"));
  }
  if (v.Enrolled) {
    actions.push(btn(t("replace_device"), () => beginFactor("")));
    actions.push(
      btn(t("new_recovery_codes"), () =>
        modal(
          "lock",
          t("replace_recovery_codes"),
          el("p", "", t("all_previous_recovery_codes_and_other")),
          div(
            "actions",
            btn(t("back"), showSecurity),
            btn(
              t("replace_codes"),
              async () => {
                const { Security } = await api("mfaCodes");
                rememberSession(Security);
                recoveryCodes(Security);
              },
              "primary",
            ),
          ),
        ),
      ),
    );
    if (!v.Admin && v.Mode === "optional")
      actions.push(
        btn(
          t("turn_off"),
          () =>
            modal(
              "problem",
              t("turn_off_two_step_verification"),
              el("p", "", t("other_processes_running_under_your_hosting")),
              div(
                "actions",
                btn(t("back"), showSecurity),
                btn(
                  t("turn_off_verification"),
                  async () => {
                    await api("mfaRemove", { Confirmation: v.Actor });
                    rememberSession();
                    if (seq === browseID) $("dialog").close();
                    await load();
                    notice(t("two_step_verification_turned_off"));
                  },
                  "primary",
                ),
              ),
            ),
          "link bad",
        ),
      );
  }
  const server =
    v.Mode === "off"
      ? t("off")
      : v.Mode === "required"
        ? t("required_for_all_accounts")
        : t("optional_for_customers_and_resellers");
  modal(
    "lock",
    t("two_step_verification"),
    el(
      "p",
      "grant-context modal-note",
      v.Actor + " · " + (v.Enrolled ? t("authenticator_connected") : t("no_authenticator_connected")),
    ),
    ...(v.Admin ? [el("p", "", t("server_policy") + " · " + server)] : []),
    ...(v.Verified
      ? [el("p", "muted", t("this_session_expires_reloading_the_page", { date: when(v.Expires) }))]
      : []),
    ...(v.Enrolled
      ? [div("actions", ...actions)]
      : v.Admin
        ? [
            el("p", "", t("connect_an_authenticator_to_protect_whm")),
            btn(t("set_up_administrator"), () => beginFactor(""), "primary"),
          ]
        : [inviteHelp(), inviteField()]),
    ...(settings.length
      ? [div("factor-admin", el("h3", "", t("server_administration")), div("actions", ...settings))]
      : []),
    div(
      "actions",
      btn(t("done"), () => $("dialog").close()),
    ),
  );
}

function factorSettings(v) {
  const seq = browseID;
  const mode = el("select", "");
  for (const [key, name] of [
    ["off", t("off")],
    ["optional", t("optional_for_customers_and_resellers")],
    ["required", t("required_for_everyone")],
  ])
    mode.append(new Option(name, key));
  mode.value = v.Mode;
  const duration = queueNumber(v.Minutes, 5, 60);
  const cli = el("input", "");
  cli.type = "checkbox";
  cli.checked = v.RequireCLI;
  const impact = el("p", "muted");
  impact.setAttribute("role", "status");
  function update() {
    cli.disabled = mode.value === "off";
    impact.textContent =
      mode.value === "off"
        ? t("turning_this_off_lets_everyone_access")
        : (mode.value === "required"
            ? t("unenrolled_users_will_need_a_setup") + " "
            : t("enrolled_users_must_still_verify") + " ") +
          (cli.checked ? t("automation_using_the_root_cli_will") : t("the_root_cli_can_run_ordinary"));
  }
  mode.onchange = cli.onchange = update;
  update();
  const save = btn(
    t("apply_settings"),
    async () => {
      if (!duration.reportValidity()) return;
      const { Security } = await api("mfaPolicy", {
        Approval: v.Approval,
        Confirmation: v.Actor,
        Auth: { Mode: mode.value, Minutes: duration.valueAsNumber, RequireCLI: cli.checked },
      });
      rememberSession(Security);
      if (seq === browseID) $("dialog").close();
      await load();
      notice(t("server_security_updated_other_sessions_and"));
    },
    "primary",
  );
  modal(
    "lock",
    t("server_verification_settings"),
    el("label", "mail-field", t("two_step_verification"), mode),
    el("label", "mail-field", t("session_length_in_minutes_5_60"), duration),
    el("label", "condition-check", cli, t("require_verification_for_the_root_cli")),
    impact,
    el("p", "", t("saving_signs_out_other_sessions_and")),
    div("actions", btn(t("back"), showSecurity), save),
  );
}

async function manageFactors() {
  const seq = ++browseID;
  const current = () => seq === browseID && $("dialog").open;
  modal("lock", t("manage_verification"), el("p", "", t("checking")));
  const { Security: v } = await api("mfaManage");
  if (!current()) return;
  const targets = v.Targets || [];
  const find = el("input", "");
  find.type = "search";
  find.placeholder = t("find_an_account_or_reseller");
  find.setAttribute("aria-label", find.placeholder);
  const list = div("factor-people factor-private");
  function draw() {
    const rows = targets.filter((t) => t.Name.includes(find.value.trim().toLowerCase()));
    list.replaceChildren();
    if (!rows.length) list.append(el("p", "", t("no_matching_accounts")));
    for (const entry of rows.slice(0, 100)) {
      const manage = btn(t("manage"), () => edit(entry));
      manage.setAttribute("aria-label", t("manage_2", { name: entry.Name }));
      list.append(
        div(
          "row",
          div(
            "grow",
            el("strong", "", entry.Name),
            el(
              "small",
              entry.Enrolled ? "ok" : "",
              entry.Enrolled ? t("connected") : entry.Pending ? t("setup_pending") : t("no_device"),
            ),
          ),
          manage,
        ),
      );
    }
    if (rows.length > 100) list.append(el("p", "", t("showing_100_of_search_for_a", { count: rows.length })));
  }
  function edit(entry) {
    const name = entry.Name;
    const data = { Target: name, Confirmation: name, Approval: entry.Approval };
    const invite = btn(
      entry.Enrolled ? t("replace_device") : t("issue_setup_code"),
      async () => {
        const { Security } = await api("mfaInvite", data);
        const item = el("code", "factor-secret factor-private", Security.Invitation);
        modal(
          "lock",
          t("setup_code_for", { name }),
          el("p", "", t("verify_the_recipients_identity_before_sharing")),
          item,
          el("p", "muted", t("use_once_before_the_code_cannot", { date: when(Security.Deadline) })),
          div("actions", btn(t("done"), manageFactors)),
        );
        setTimeout(() => {
          if (item.isConnected) item.textContent = t("expired");
        }, setupMinutes * 60000);
      },
      "primary",
    );
    modal(
      "lock",
      t("verification_for", { name }),
      el("p", "factor-private", t("issuing_a_code_immediately_disconnects_the")),
      ...(entry.Enrolled
        ? [
            btn(t("end_all_sessions"), async () => {
              await api("mfaSignOut", data);
              if (current()) await manageFactors();
            }),
          ]
        : []),
      ...(entry.Pending && v.Mode === "optional"
        ? [
            btn(
              t("remove_setup_requirement"),
              async () => {
                await api("mfaRelease", data);
                if (current()) await manageFactors();
              },
              "link bad",
            ),
          ]
        : []),
      div("actions", btn(t("back"), manageFactors), invite),
    );
  }
  find.oninput = draw;
  draw();
  modal(
    "lock",
    t("manage_verification"),
    el("p", "", t("only_active_enrolled_hosting_accounts_and")),
    div("ftp-search", find),
    list,
    div("actions", btn(t("back"), showSecurity)),
  );
}
