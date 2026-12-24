// Verification lives only in this page. No tokens in URLs, cookies or storage.
function rememberSession(v) {
  clearTimeout(sessionTimer);
  sessionToken = v?.Session || "";
  if (sessionToken && v.Expires) {
    const ms = Math.max(0, Date.parse(v.Expires) - Date.now());
    sessionTimer = setTimeout(() => lockPanel().catch(report), ms);
  }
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
  if (enabled || !active || isAdmin()) bar.append(btn("Security", showSecurity, "link", "lock"));
  if (sessionToken) bar.append(btn("Lock", lockPanel));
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
  input.maxLength = numeric ? 6 : 40;
  input.spellcheck = false;
  input.required = true;
  const error = el("p", "bad");
  error.id = "verification-error";
  error.setAttribute("role", "alert");
  const submit = btn(
    action,
    async () => {
      const value = input.value.trim();
      if (!value || (numeric && !/^[0-9]{6}$/.test(value))) {
        error.textContent = numeric ? "Enter six digits." : "Enter your code.";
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

function requestFactor(v, alternate = false) {
  rememberSession();
  if (v.Enrolled) {
    const title = v.Verified ? "Verify again" : "Verify your identity";
    authPage(
      title,
      v.Actor,
      el(
        "p",
        "",
        alternate
          ? "Enter one unused recovery code. This code will stop working after you use it."
          : "Open your authenticator app and enter the current code for TheBackup.",
      ),
      codeEntry(alternate ? "Recovery code" : "Six-digit code", "Verify", !alternate, async (Code) => {
        const { Security } = await api("mfaUnlock", { Auth: { Code } });
        rememberSession(Security);
        await load();
        if (v.Verified) notice("Verified. Open Security again to continue.");
      }),
      btn(
        alternate ? "Use authenticator app" : "Use a recovery code",
        () => requestFactor(v, !alternate),
        "link",
      ),
      el(
        "p",
        "muted",
        v.Admin
          ? "Lost your device and codes? Use the administrator recovery command on the server."
          : "Lost your device and codes? Contact the server administrator.",
      ),
    );
  } else if (v.Admin) {
    authPage(
      "Set up your authenticator",
      v.Actor,
      el(
        "p",
        "",
        "This server requires a new administrator authenticator. Existing devices and recovery codes cannot unlock it.",
      ),
      btn("Start setup", () => beginFactor(""), "primary"),
    );
  } else {
    authPage("Set up two-step verification", v.Actor, inviteHelp(), inviteField());
  }
}

const inviteHelp = () =>
  el(
    "p",
    "",
    "Ask the WHM administrator for a setup code. It is valid for ten minutes and can start one enrolment.",
  );
const inviteField = () => codeEntry("Setup code", "Continue", false, beginFactor);

async function beginFactor(Code) {
  const { Security: v } = await api("mfaBegin", { Auth: { Code } });
  const qr = el("img", "");
  qr.alt = "Scan with your authenticator app or use the manual key below";
  qr.src = "data:image/png;base64," + v.QR;
  const manual = el(
    "details",
    "",
    el("summary", "", "Enter the key manually"),
    el("code", "factor-secret", v.SetupKey),
  );
  const node = div(
    "factor-setup",
    qr,
    div(
      "",
      el("p", "", "Scan the QR code with your authenticator app. Keep the setup key private."),
      manual,
      el("p", "muted", "Finish by " + when(v.Deadline) + "."),
    ),
  );
  authPage(
    "Connect an authenticator",
    v.Actor,
    node,
    codeEntry("Six-digit code", "Confirm setup", true, async (code) => {
      const { Security } = await api("mfaConfirm", { Auth: { Ticket: v.Ticket, Code: code } });
      rememberSession(Security);
      recoveryCodes(Security);
    }),
    btn(
      "Cancel setup",
      async () => {
        node.replaceChildren();
        await api("mfaCancel", { Auth: { Ticket: v.Ticket } });
        await load();
      },
      "link",
    ),
  );
  const duration = Math.max(0, Date.parse(v.Deadline) - Date.now());
  setTimeout(() => {
    if (node.isConnected) {
      node.replaceChildren(el("p", "bad", "Setup expired. Refresh and start again."));
      load().catch(report);
    }
  }, duration);
}

function recoveryCodes(v) {
  const saved = el("input", "");
  saved.type = "checkbox";
  const done = btn("Continue to backups", () => load(), "primary");
  done.disabled = true;
  saved.onchange = () => {
    done.disabled = !saved.checked;
  };
  authPage(
    "Save your recovery codes",
    v.Actor,
    el(
      "p",
      "",
      "Each code works once in place of your authenticator. Store them somewhere private, away from this server. You will only see them here.",
    ),
    div("factor-codes", ...v.BackupCodes.map((code) => el("code", "", code))),
    el("label", "condition-check", saved, "I saved my recovery codes."),
    done,
  );
}

async function showSecurity() {
  const { Security: v } = await api("mfaStatus");
  if (v.Admin && v.Enrolled && !v.Verified) return requestFactor(v);
  const actions = [];
  const settings = [];
  if (v.Admin && v.Verified) {
    settings.push(btn("Server settings", () => factorSettings(v), "", "policy"));
    if (v.Mode !== "off") settings.push(btn("Manage users", manageFactors, "", "accounts"));
  }
  if (v.Enrolled) {
    actions.push(btn("Replace device", () => beginFactor("")));
    actions.push(
      btn("New recovery codes", () =>
        modal(
          "Replace recovery codes?",
          el(
            "p",
            "",
            "All previous recovery codes and other sessions will stop working. Your authenticator stays connected.",
          ),
          div(
            "actions",
            btn("Back", showSecurity),
            btn(
              "Replace codes",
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
          "Turn off",
          () =>
            modal(
              "Turn off two-step verification?",
              el(
                "p",
                "",
                "Other processes running under your hosting account will be able to access TheBackup without a code.",
              ),
              div(
                "actions",
                btn("Back", showSecurity),
                btn(
                  "Turn off verification",
                  async () => {
                    await api("mfaRemove", { Confirmation: v.Actor });
                    rememberSession();
                    $("dialog").close();
                    await load();
                    notice("Two-step verification turned off.");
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
      ? "Off"
      : v.Mode === "required"
        ? "Required for all accounts"
        : "Optional for customers and resellers";
  modal(
    "Two-step verification",
    el(
      "p",
      "grant-context",
      v.Actor + " · " + (v.Enrolled ? "Authenticator connected" : "No authenticator connected"),
    ),
    ...(v.Admin ? [el("p", "", "Server policy · " + server)] : []),
    ...(v.Verified
      ? [
          el(
            "p",
            "muted",
            "This session expires " + when(v.Expires) + ". Reloading the page ends access from this tab.",
          ),
        ]
      : []),
    ...(v.Enrolled
      ? [div("actions", ...actions)]
      : v.Admin
        ? [
            el(
              "p",
              "",
              "Connect an authenticator to protect WHM and the root CLI. Customer and reseller enrolment starts as optional. Check scripts that use the CLI before enabling this.",
            ),
            btn("Set up administrator", () => beginFactor(""), "primary"),
          ]
        : [inviteHelp(), inviteField()]),
    ...(settings.length
      ? [div("factor-admin", el("h3", "", "Server administration"), div("actions", ...settings))]
      : []),
    div(
      "actions",
      btn("Done", () => $("dialog").close()),
    ),
  );
}

function factorSettings(v) {
  const mode = el("select", "");
  for (const [key, name] of [
    ["off", "Off"],
    ["optional", "Optional for customers and resellers"],
    ["required", "Required for everyone"],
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
        ? "Turning this off lets everyone access TheBackup without verification. Existing devices are retained."
        : (mode.value === "required"
            ? "Unenrolled users will need a setup code from you. "
            : "Enrolled users must still verify. ") +
          (cli.checked
            ? "Automation using the root CLI will also need a verified session."
            : "The root CLI can run ordinary operations without a code. Security changes still require verification.");
  }
  mode.onchange = cli.onchange = update;
  update();
  const save = btn(
    "Apply settings",
    async () => {
      if (!duration.reportValidity()) return;
      const { Security } = await api("mfaPolicy", {
        Approval: v.Approval,
        Confirmation: v.Actor,
        Auth: { Mode: mode.value, Minutes: duration.valueAsNumber, RequireCLI: cli.checked },
      });
      rememberSession(Security);
      $("dialog").close();
      await load();
      notice(
        "Server security updated. Other sessions and outstanding setup codes have ended. Update the recovery vault.",
      );
    },
    "primary",
  );
  modal(
    "Server verification settings",
    el("label", "mail-field", "Two-step verification", mode),
    el("label", "mail-field", "Session length in minutes (5–60)", duration),
    el("label", "condition-check", cli, "Require verification for the root CLI"),
    impact,
    el(
      "p",
      "",
      "Saving signs out other sessions and cancels setup codes. The customer and reseller CLI follows the same rules as their panel.",
    ),
    div("actions", btn("Back", showSecurity), save),
  );
}

async function manageFactors() {
  const { Security: v } = await api("mfaManage");
  const targets = v.Targets || [];
  const find = el("input", "");
  find.type = "search";
  find.placeholder = "Find an account or reseller";
  find.setAttribute("aria-label", find.placeholder);
  const list = div("factor-people factor-private");
  function draw() {
    const rows = targets.filter((t) => t.Name.includes(find.value.trim().toLowerCase()));
    list.replaceChildren();
    if (!rows.length) list.append(el("p", "", "No matching accounts."));
    for (const entry of rows.slice(0, 100)) {
      const manage = btn("Manage", () => edit(entry));
      manage.setAttribute("aria-label", "Manage " + entry.Name);
      list.append(
        div(
          "row",
          div(
            "grow",
            el("strong", "", entry.Name),
            el(
              "small",
              entry.Enrolled ? "ok" : "",
              entry.Enrolled ? "Connected" : entry.Pending ? "Setup pending" : "No device",
            ),
          ),
          manage,
        ),
      );
    }
    if (rows.length > 100)
      list.append(el("p", "", "Showing 100 of " + rows.length + ". Search for a name to narrow the list."));
  }
  function edit(entry) {
    const name = entry.Name;
    const data = { Target: name, Confirmation: name, Approval: entry.Approval };
    const invite = btn(
      entry.Enrolled ? "Replace device" : "Issue setup code",
      async () => {
        const { Security } = await api("mfaInvite", data);
        const item = el("code", "factor-secret factor-private", Security.Invitation);
        modal(
          "Setup code for " + name,
          el("p", "", "Verify the recipient’s identity before sharing this code through a private channel."),
          item,
          el(
            "p",
            "muted",
            "Use once before " + when(Security.Deadline) + ". The code cannot be shown again.",
          ),
          div("actions", btn("Done", manageFactors)),
        );
        setTimeout(
          () => {
            if (item.isConnected) item.textContent = "Expired";
          },
          Math.max(0, Date.parse(Security.Deadline) - Date.now()),
        );
      },
      "primary",
    );
    modal(
      "Verification for " + name,
      el(
        "p",
        "factor-private",
        "Issuing a code immediately disconnects the previous authenticator, ends all sessions and requires setup before this user can access TheBackup. Verify the owner first.",
      ),
      div("actions", btn("Back", manageFactors), invite),
      ...(entry.Enrolled
        ? [
            btn("End all sessions", async () => {
              await api("mfaSignOut", data);
              await manageFactors();
            }),
          ]
        : []),
      ...(entry.Pending && v.Mode === "optional"
        ? [
            btn(
              "Remove setup requirement",
              async () => {
                await api("mfaRelease", data);
                await manageFactors();
              },
              "link bad",
            ),
          ]
        : []),
    );
  }
  find.oninput = draw;
  draw();
  modal(
    "Manage verification",
    el(
      "p",
      "",
      "Only active, enrolled hosting accounts and linked resellers are listed. Each login uses its own device.",
    ),
    div("ftp-search", find),
    list,
    div("actions", btn("Back", showSecurity)),
  );
}
