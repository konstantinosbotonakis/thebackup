const archiveFormats = { tar: t("archived_tar"), "tar.gz": t("compressed_tar_gz") };
const backupFormat = (format) => archiveFormats[format] || t("incremental");

function formatEditor(value) {
  const box = groupSelect({ "": t("incremental"), ...archiveFormats }, value || "");
  const description = el("p", "muted");
  description.setAttribute("role", "status");
  function update() {
    description.textContent = box.value
      ? box.value === "tar"
        ? t("stores_a_verified_tar_archive_alongside")
        : t("stores_a_verified_gzip_compressed_tar")
      : t("saves_changed_blocks_and_keeps_files");
  }
  box.onchange = update;
  update();
  return { box, element: div("archive-format", el("label", "", t("backup_format"), box), description) };
}

function archiveDownload(point, copy = "", protectedSet = {}) {
  const admin = isAdmin();
  const whole = active.Directory
    ? t("server_directory")
    : point.Partial
      ? t("selected_components")
      : t("full_account_package");
  const allowedHome = !active.Directory && pointFiles(point);
  const scope = groupSelect(
    { ...(admin ? { "": whole } : {}), ...(allowedHome ? { homedir: t("saved_home_files") } : {}) },
    admin ? "" : "homedir",
  );
  const format = groupSelect(archiveFormats, point.Archive?.Format || "tar.gz");
  const details = div("archive-details");
  const prepare = btn(
    t("prepare_download"),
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
    if (prepare.disabled) details.append(el("p", "bad", t("this_archive_is_missing_check_the")));
    else if (saved)
      details.append(
        el("p", "", bytes(saved.Bytes) + " · " + t("stored_archive_thebackup_checks_the_file")),
        el("strong", "", "SHA-256"),
        el("code", "archive-hash", saved.SHA256),
      );
    else details.append(el("p", "", t("prepared_on_demand_from_this_recovery")));
    if (home) details.append(el("p", "", t("only_saved_home_files_are_included")));
    else if (point.Partial) details.append(el("p", "", t("this_partial_archive_cannot_recreate_a")));
    else if (point.Account) details.append(el("p", "", t("this_can_include_database_dumps_mail")));
  }
  scope.onchange = format.onchange = show;
  show();
  modal(
    "down",
    admin ? t("download_archive") : t("download_home_files"),
    el(
      "p",
      "",
      [
        active.Name,
        copy ? t("secondary_2") + " · " + copy : "",
        protectedSet.LockSet ? t("protected_set") + " · " + protectedSet.LockSet.slice(0, 8) : "",
        when(point.Time),
      ]
        .filter(Boolean)
        .join(" · "),
    ),
    div(
      "archive-options",
      ...(scope.options.length > 1 ? [el("label", "", t("contents"), scope)] : []),
      el("label", "", t("archive_format"), format),
    ),
    details,
    el("p", "", t("the_unencrypted_download_will_be_available")),
    div(
      "actions",
      btn(t("cancel"), () => $("dialog").close()),
      prepare,
    ),
  );
}
