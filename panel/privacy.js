const noticeTitles = { Agreement: "User agreement", Policy: "Privacy policy" };
const noticeText = (policy, key, heading = "h3") =>
  div("condition-sample", el(heading, "", noticeTitles[key]), el("p", "condition-text", policy[key]));
const noticesButton = () => btn("User notices", manageNotices, "", "lock");

async function manageNotices() {
  const seq = ++browseID;
  modal("User notices", el("p", "", "Loading notices…"));
  const { Privacy } = await api("privacy");
  if (seq !== browseID || !$("dialog").open) return;
  const editor = div("notices-private");
  const fields = {},
    counts = {};
  const review = btn("Review changes", preview, "primary");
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
          ? "Shorten this notice to 6,000 bytes."
          : "Remove control or hidden formatting characters."
        : size
          ? size.toLocaleString() + " of 6,000 bytes"
          : "Off · leave blank to hide this notice";
      if (bad) valid = false;
      if (value(key) !== Privacy[key]) changed = true;
    }
    review.disabled = !valid || !changed;
  }
  function show() {
    modal(
      "User notices",
      el(
        "p",
        "",
        "All cPanel users and resellers on this server must acknowledge each active notice before using TheBackup. Use plain text. Leave both blank to turn this off.",
      ),
      editor,
      div(
        "actions condition-actions",
        btn("Cancel", () => $("dialog").close()),
        review,
      ),
    );
  }
  function preview() {
    const Notices = { Agreement: value("Agreement"), Policy: value("Policy"), Revision: Privacy.Revision };
    const items = Object.keys(fields).filter((key) => Notices[key]);
    const save = btn(
      items.length ? "Save notices" : "Turn off notices",
      async () => {
        await api("savePrivacy", { Notices });
        $("dialog").close();
        notice("User notices saved. Update the recovery vault.");
      },
      "primary",
    );
    modal(
      "Review user notices",
      el(
        "p",
        "",
        items.length
          ? "Users must acknowledge these notices again on their next request. Jobs already accepted can finish."
          : "No acknowledgement will be required for access. Restore conditions still apply.",
      ),
      div("notices-private", ...items.map((key) => noticeText(Notices, key))),
      div("actions condition-actions", btn("Back", show), save),
    );
  }
  update();
  show();
}

async function viewNotices() {
  const seq = ++browseID;
  const { Privacy: p } = await api("privacy");
  if (seq !== browseID) return;
  if (!p.AcceptedAt) return requestNotices(p);
  modal(
    "Privacy and terms",
    el("p", "", "Acknowledged " + when(p.AcceptedAt)),
    div(
      "notices-private",
      ...Object.keys(noticeTitles)
        .filter((k) => p[k])
        .map((k) => noticeText(p, k)),
    ),
    div(
      "actions",
      btn("Done", () => $("dialog").close()),
    ),
  );
}

function requestNotices(p) {
  clearAccount();
  if (sessionToken) $("security").append(btn("Lock", lockPanel, "", "lock"));
  notice();
  document.title = "Privacy and terms · TheBackup";
  $("view").inert = false;
  $("nav").inert = false;
  $("view").setAttribute("aria-busy", "false");
  const title = el("h1", "", "Privacy and terms");
  title.tabIndex = -1;
  const article = el(
    "article",
    "panel notice-review",
    title,
    el(
      "p",
      "",
      "Your hosting provider requires acknowledgement before you can access backups on this server.",
    ),
  );
  const checked = {};
  const accept = btn(
    "Continue to backups",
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
        key === "Policy" ? "I acknowledge the privacy policy" : "I accept the user agreement",
      ),
    );
  }
  article.append(
    div(
      "actions",
      btn("Decline", () => {
        $("view").replaceChildren();
        empty(
          "Backups are locked",
          "No acknowledgement was saved. You can review these notices again at any time.",
        );
        const again = btn("Review notices", () => load());
        $("view").querySelector(".empty").append(again);
        again.focus();
      }),
      accept,
    ),
  );
  $("view").replaceChildren(article);
  title.focus();
}
