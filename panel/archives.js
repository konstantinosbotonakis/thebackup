const archiveFormats = { tar: "Archived (.tar)", "tar.gz": "Compressed (.tar.gz)" };
const backupFormat = (format) => archiveFormats[format] || "Incremental";

function formatEditor(value) {
  const box = groupSelect({ "": "Incremental", ...archiveFormats }, value || "");
  const description = el("p", "muted");
  description.setAttribute("role", "status");
  function update() {
    description.textContent = box.value
      ? "Stores a verified " +
        (box.value === "tar" ? "tar" : "gzip-compressed tar") +
        " archive alongside the browsable files. This adds storage and reads the backup again to check the archive."
      : "Saves changed blocks and keeps files browsable. You can prepare an archive when you need one.";
  }
  box.onchange = update;
  update();
  return { box, element: div("archive-format", el("label", "", "Backup format", box), description) };
}

function archiveDownload(point, copy = "", protectedSet = {}) {
  const admin = isAdmin();
  const whole = active.Directory
    ? "Server directory"
    : point.Partial
      ? "Selected components"
      : "Full account package";
  const allowedHome = !active.Directory && pointFiles(point);
  const scope = groupSelect(
    { ...(admin ? { "": whole } : {}), ...(allowedHome ? { homedir: "Saved home files" } : {}) },
    admin ? "" : "homedir",
  );
  const format = groupSelect(archiveFormats, point.Archive?.Format || "tar.gz");
  const details = div("archive-details");
  const prepare = btn(
    "Prepare download",
    () =>
      submit("downloadArchive", {
        ID: point.ID,
        Path: scope.value,
        Format: format.value,
        Target: copy,
        ...protectedSet,
      }),
    "primary",
    "down",
  );
  function show() {
    const home = scope.value === "homedir";
    const saved = !home && point.Archive?.Format === format.value ? point.Archive : null;
    const prefix = home ? "home" : point.Partial ? "partial" : point.Account ? "cpmove" : "directory";
    const name = prefix + "-" + active.Name + "." + format.value;
    details.replaceChildren(el("code", "", name));
    prepare.disabled = !!saved && !saved.Snapshot;
    if (prepare.disabled)
      details.append(
        el(
          "p",
          "bad",
          "This archive is missing. Check the repository or select the other format to rebuild from the saved files.",
        ),
      );
    else if (saved)
      details.append(
        el(
          "p",
          "",
          bytes(saved.Bytes) + " · Stored archive. TheBackup checks the file again before download.",
        ),
        el("strong", "", "SHA-256"),
        el("code", "archive-hash", saved.SHA256),
      );
    else details.append(el("p", "", "Prepared on demand from this recovery point."));
    if (home)
      details.append(
        el("p", "", "Only saved home files are included. They may contain private messages or credentials."),
      );
    else if (point.Partial)
      details.append(el("p", "", "This partial archive cannot recreate a complete account."));
    else if (point.Account)
      details.append(
        el(
          "p",
          "",
          "This can include database dumps, mail and private keys. Keep the downloaded file secure.",
        ),
      );
  }
  scope.onchange = format.onchange = show;
  show();
  modal(
    admin ? "Download archive" : "Download home files",
    el(
      "p",
      "",
      [
        active.Name,
        copy ? "Secondary · " + copy : "",
        protectedSet.LockSet ? "Protected set · " + protectedSet.LockSet.slice(0, 8) : "",
        when(point.Time),
      ]
        .filter(Boolean)
        .join(" · "),
    ),
    div(
      "archive-options",
      ...(scope.options.length > 1 ? [el("label", "", "Contents", scope)] : []),
      el("label", "", "Archive format", format),
    ),
    details,
    el("p", "", "The unencrypted download will be available to you in Activity for 30 minutes."),
    div(
      "actions",
      btn("Cancel", () => $("dialog").close()),
      prepare,
    ),
  );
}
