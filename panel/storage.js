const storageModes = { active: "Active", readonly: "Read-only", disabled: "Disabled" };

function storageLabel(p) {
  return p.Name + " · " + p.Type.toUpperCase();
}
function storageName(value = "") {
  const box = el("input", "");
  box.required = true;
  box.maxLength = 16;
  box.pattern = "[a-z][a-z0-9]{0,15}";
  box.title = "Start with a lowercase letter. Use up to 16 lowercase letters and digits.";
  box.value = value;
  box.autocomplete = "off";
  return box;
}

async function refreshStorage(message) {
  $("dialog").close();
  await load(active?.Name, "storage");
  notice(message);
}

function editStorage(profiles, current) {
  const roots = profiles.filter((p) => !p.Root && p.Available);
  if (!current && !roots.length) {
    modal("New destination", el("p", "", "Enable a server storage location first."));
    return;
  }
  const name = storageName(current?.Name);
  const parent = el("select", "");
  for (const p of roots) parent.append(new Option(storageLabel(p), p.Name));
  const mode = groupSelect(storageModes, current?.Mode || "active");
  const limit = queueNumber(current?.DiskLimit || 0, 0, 100);
  const budget = queueNumber(current?.BudgetMiB || 0, 0, 2 ** 32);
  const connections = queueNumber(current?.Connections || 0, 0, 64);
  const cap = div(
    "storage-cap",
    el("label", "", "Stop new backups at disk usage (%)", limit),
    el(
      "small",
      "muted",
      "Zero disables this limit. New writes stop at the threshold or if usage cannot be checked.",
    ),
  );
  const objectCap = div(
    "storage-cap",
    el("label", "", "Budget per S3 repository (MiB)", budget),
    el(
      "small",
      "muted",
      "Zero disables the budget. TheBackup lists current objects before writes. Your provider may charge for those requests.",
    ),
  );
  const inherited = el("small", "muted");
  const root = () => current || roots[parent.selectedIndex];
  const message = el("p", "");
  function update() {
    cap.hidden = !["local", "sftp"].includes(root().Type);
    objectCap.hidden = root().Type !== "s3";
    const higher = current ? profiles.find((p) => p.Name === current.Root) : root();
    const higherLimit = higher?.Limits;
    inherited.textContent = higherLimit?.BudgetMiB
      ? "The parent budget of " + bytes(higherLimit.BudgetMiB * 2 ** 20) + " per repository also applies."
      : higherLimit?.DiskLimit
        ? "The parent stops writes at " + higherLimit.DiskLimit + "% usage."
        : "";
    inherited.hidden = !inherited.textContent;
    message.textContent =
      mode.value === "disabled"
        ? "All reads and writes to this destination stop."
        : mode.value === "readonly"
          ? "Allow inspection, downloads and recovery. New backups, copies and expiry stop."
          : "Allow backups, recovery and configured retention.";
  }
  parent.onchange = mode.onchange = update;
  update();
  const warning = el("p", "bad");
  warning.setAttribute("role", "alert");
  async function save() {
    if (
      !name.reportValidity() ||
      !connections.reportValidity() ||
      (!cap.hidden && !limit.reportValidity()) ||
      (!objectCap.hidden && !budget.reportValidity())
    )
      return;
    if (!current && profiles.some((p) => p.Name === name.value)) {
      warning.textContent = "This name is already in use.";
      name.focus();
      return;
    }
    const Profile = {
      Name: name.value,
      Root: current ? current.Root : parent.value,
      Mode: mode.value,
      DiskLimit: cap.hidden ? 0 : limit.valueAsNumber,
      BudgetMiB: objectCap.hidden ? 0 : budget.valueAsNumber,
      Connections: connections.valueAsNumber,
    };
    try {
      await api("saveStorage", { Profile, Approval: root().Version });
    } catch (error) {
      warning.textContent = error.message;
      return;
    }
    await refreshStorage("Destination saved. Refresh the recovery vault to include these settings.");
  }
  modal(
    current ? "Edit " + current.Name : "New destination",
    el(
      "p",
      "",
      current
        ? "Changes apply to this destination and any destinations under it. Affected repositories · " +
            current.Accounts +
            "."
        : "Choose a server location. TheBackup will create a separate folder there when the first account uses this destination.",
    ),
    div(
      "storage-form",
      ...(current ? [] : [el("label", "", "Name", name), el("label", "", "Server location", parent)]),
      el("label", "", "Access", mode),
      message,
      cap,
      objectCap,
      inherited,
      el("label", "", "Connections per operation", connections),
      el(
        "small",
        "muted",
        "Use 1–64 connections or zero for the backend default. Parent limits still apply.",
      ),
      warning,
    ),
    div(
      "actions",
      btn("Cancel", () => $("dialog").close()),
      btn("Save destination", save, "primary"),
    ),
  );
}

function removeStorage(p) {
  modal(
    "Remove " + p.Name + "?",
    el("p", "", "This removes an unused profile. Stored data, keys and server locations stay in place."),
    div(
      "actions",
      btn("Cancel", () => $("dialog").close()),
      btn(
        "Remove profile",
        async () => {
          await api("removeStorage", { Profile: { Name: p.Name }, Approval: p.Version });
          await refreshStorage("Destination profile removed.");
        },
        "bad",
      ),
    ),
  );
}

function attachStorage(profiles, stores) {
  const account = active.Name;
  const used = new Set(stores.map((r) => r.Destination));
  const options = profiles.filter(
    (p) => p.Available && !used.has(p.Name) && !profiles.some((c) => c.Root === p.Name && used.has(c.Name)),
  );
  if (!options.length) {
    modal("Add secondary copy", el("p", "", "Create or enable another destination for this account first."));
    return;
  }
  const label = storageName();
  const dest = el("select", "");
  for (const p of options) dest.append(new Option(storageLabel(p), p.Name));
  const note = el("p", "");
  dest.onchange = () => {
    note.textContent =
      options[dest.selectedIndex].Type === "local"
        ? "A local copy shares this server’s failure risk. Keep a separate off-site copy."
        : "The service uses the server’s existing connection settings.";
  };
  dest.onchange();
  const error = el("p", "bad");
  error.setAttribute("role", "alert");
  const add = btn(
    "Create secondary",
    async () => {
      if (!label.reportValidity()) return;
      if (stores.some((r) => r.Label === label.value)) {
        error.textContent = "This copy label is already in use.";
        label.focus();
        return;
      }
      const choice = options[dest.selectedIndex];
      error.textContent = "";
      add.textContent = "Creating repository…";
      try {
        await api(
          "attachStorage",
          { Destination: choice.Name, Approval: choice.Version, Target: label.value },
          account,
        );
      } catch (e) {
        error.textContent = e.message;
        add.textContent = "Create secondary";
        return;
      }
      await refreshStorage(
        "Secondary added for " + account + ". Update the recovery vault, then sync copies.",
      );
    },
    "primary",
  );
  modal(
    "Add secondary for " + account,
    el(
      "p",
      "",
      "Create a new encrypted repository with its own key. Sync copies afterwards or wait for the next successful backup.",
    ),
    div(
      "storage-form",
      el("label", "", "Copy label", label),
      el("label", "", "Destination", dest),
      note,
      error,
    ),
    div(
      "actions",
      btn("Cancel", () => $("dialog").close()),
      add,
    ),
  );
}

function storageCapacity(p) {
  const box = div("storage-usage");
  const report = div("");
  report.setAttribute("role", "status");
  const object = p.Type === "s3",
    repo = !!p.Account;
  const label = repo ? (p.Label || "primary") + " on " + p.Account : p.Name;
  const { DiskLimit: limit, BudgetMiB } = p.Limits;
  const budget = BudgetMiB * 2 ** 20;
  const policy = object
    ? budget
      ? bytes(budget) + " budget per repository"
      : "No repository budget"
    : limit
      ? "Stop writes at " + limit + "% used"
      : "No disk limit";
  const tip = (text, css = "muted") => el("small", css, text);
  if (p.Changed || p.Limits.Disabled || p.Held)
    return tip(p.Changed ? "Review the location" : p.Held ? "On recovery hold" : "Checks disabled");
  if (!["local", "sftp", "s3"].includes(p.Type)) return tip("Check capacity with your provider");
  if (object && !repo) return tip(policy);

  function show(usage) {
    const { Total, Available, Used, Objects, Checked, Parent, AtLimit } = usage;
    const size = object ? budget : Total;
    const used = object ? Used : Total - Available;
    const percent = size ? (used / size) * 100 : 0;
    const full = AtLimit ?? (limit > 0 && percent >= limit);
    const description = object
      ? bytes(used) +
        (budget ? " of " + bytes(budget) : "") +
        " · " +
        Objects.toLocaleString() +
        (Objects === 1 ? " object" : " objects")
      : Math.floor(percent) +
        "% used · " +
        bytes(Available) +
        " free" +
        (limit ? " · Limit " + limit + "%" : "");
    report.replaceChildren();
    if (size) {
      const bar = el("progress", full ? "at-limit" : "");
      bar.max = 100;
      bar.value = Math.min(percent, 100);
      bar.setAttribute("aria-label", label + (object ? " repository budget" : " volume used"));
      bar.setAttribute("aria-valuetext", description);
      report.append(bar);
    }
    report.append(tip(description, full ? "bad" : "muted"));
    if (full)
      report.append(tip("Limit reached. New backups and copies to this location are blocked.", "bad"));
    if (Parent) report.append(tip("Parent volume · Folder not created yet"));
    if (Checked) report.append(tip("Checked " + when(Checked)));
  }
  box.append(report);
  if (p.Usage) show(p.Usage);
  else report.append(tip(p.Type === "local" ? "Capacity unavailable" : policy));
  if (p.Type !== "local") {
    const action = object ? "Measure usage" : "Check capacity";
    const button = btn(
      action,
      async () => {
        report.replaceChildren(tip(object ? "Counting current objects…" : "Checking free space…"));
        report.setAttribute("aria-busy", "true");
        try {
          const selection = repo ? { Target: p.Label } : { Destination: p.Name };
          const { Capacity } = await api(
            "storageCapacity",
            { ...selection, Approval: p.Version },
            p.Account || "",
          );
          if (box.isConnected) show(Capacity);
        } catch (error) {
          if (box.isConnected) report.replaceChildren(tip(policy), tip(error.message, "bad"));
        } finally {
          report.setAttribute("aria-busy", "false");
        }
      },
      "link",
    );
    button.setAttribute("aria-label", action + " for " + label);
    box.append(button);
  }
  return box;
}

async function browseCopy(repository) {
  const seq = ++browseID;
  const title = "Secondary · " + repository.Label;
  modal(title, el("p", "", "Checking the repository and loading its recovery points…"));
  const { CopyPoints = [] } = await api("copyPoints", { Target: repository.Label }, repository.Account);
  if (seq !== browseID || !$("dialog").open || active?.Name !== repository.Account) return;
  if (!CopyPoints.length) {
    modal(
      title,
      el("p", "", "There are no recovery points here yet. Run Sync copies to populate this repository."),
    );
    return;
  }
  const points = el("select", "");
  for (const p of CopyPoints) points.append(new Option(when(p.Time) + " · " + p.ID.slice(0, 8), p.ID));
  const detail = el("p", "");
  detail.setAttribute("role", "status");
  points.onchange = () => {
    const p = CopyPoints[points.selectedIndex];
    detail.textContent = pointLabel(p) + " · " + bytes(p.Bytes);
  };
  points.onchange();
  modal(
    title,
    el("p", "", repository.Account + " · Download from this copy even when the primary is offline."),
    div("storage-form", el("label", "", "Recovery point", points), detail),
    div(
      "actions",
      btn("Cancel", () => $("dialog").close()),
      btn(
        "Choose archive",
        () => archiveDownload(CopyPoints[points.selectedIndex], repository.Label),
        "primary",
        "down",
      ),
    ),
  );
}

async function storageView() {
  const box = div("storage-view", el("p", "muted", "Reading storage settings…"));
  $("view").append(box);
  const { Storage } = await api("storage");
  if (!box.isConnected) return;
  const profiles = Storage.Profiles || [];
  const stores = (Storage.Repositories || []).filter((r) => r.Account === active?.Name);
  box.remove();
  head(
    "Storage",
    "Server destinations and encrypted account repositories.",
    btn("Refresh", () => load()),
    ...(!active ? [btn("Enrol account", enrol)] : []),
    btn("New destination", () => editStorage(profiles), "primary", "plus"),
  );
  if (active) {
    const area = div("panel");
    for (const r of stores) {
      const status = el(
        "small",
        "muted",
        r.Held
          ? "On recovery hold"
          : r.Pinned
            ? "Repository identity recorded"
            : "Older repository · Identity not recorded",
      );
      status.setAttribute("role", "status");
      const check = btn(
        "Check storage",
        async () => {
          status.textContent = "Checking credentials and reading repository data…";
          status.className = "muted";
          try {
            const { StorageCheck: c } = await api("checkStorage", { Target: r.Label }, r.Account);
            status.className = c.Pinned ? "ok" : "muted";
            status.textContent = [
              c.Pinned ? "Identity verified" : "Connected · Identity not recorded",
              c.Points + (c.Points === 1 ? " recovery point" : " recovery points"),
              bytes(c.Referenced) + " referenced",
              c.Points ? "Latest " + when(c.Latest) : "",
            ]
              .filter(Boolean)
              .join(" · ");
          } catch (e) {
            status.className = "bad";
            status.textContent = e.message;
          }
        },
        "",
        "check",
      );
      check.setAttribute("aria-label", "Check storage for " + (r.Label || "primary") + " on " + r.Account);
      check.disabled = r.Held || r.Limits.Disabled;
      area.append(
        div(
          "row",
          div(
            "grow",
            el("strong", "", r.Label ? "Secondary · " + r.Label : "Primary"),
            el("small", "", (r.Destination || "Server configuration") + " · " + r.Type.toUpperCase()),
            status,
            ...(!r.Held && ["sftp", "s3"].includes(r.Type) ? [storageCapacity(r)] : []),
          ),
          div(
            "actions",
            ...(r.Label && !r.Held && !r.Limits.Disabled
              ? [btn("Recovery points", () => browseCopy(r), "", "history")]
              : []),
            check,
          ),
        ),
      );
    }
    $("view").append(
      div(
        "storage-heading",
        el("h2", "", "Repositories for " + active.Name),
        ...(!active.Held
          ? [
              div(
                "actions",
                ...(active.Copies?.length ? [btn("Sync copies", () => confirmTask("sync"))] : []),
                btn("Add secondary copy", () => attachStorage(profiles, stores), "", "plus"),
              ),
            ]
          : []),
      ),
      area,
      el(
        "p",
        "storage-note muted",
        "Check storage reads the catalogue and referenced data size. Use Check all data in Settings to verify every stored block." +
          (stores.some((r) => r.Type === "s3")
            ? " Measure usage lists current S3 objects. Versions and incomplete uploads are excluded. Your provider may charge for listing."
            : ""),
      ),
    );
  }
  const rows = div("panel");
  for (const p of profiles) {
    const stateText = p.Changed
      ? "Location changed"
      : !p.Available && p.Mode === "active"
        ? "Parent restricted"
        : storageModes[p.Mode];
    const stats = [
      p.Type.toUpperCase(),
      p.Root ? "Under " + p.Root : "Server location",
      p.Accounts + (p.Accounts === 1 ? " repository" : " repositories"),
      p.Groups ? p.Groups + " shared jobs" : "",
      p.Limits.Connections
        ? p.Limits.Connections + (p.Limits.Connections === 1 ? " connection" : " connections")
        : "",
    ]
      .filter(Boolean)
      .join(" · ");
    const actions = div("actions");
    if (!p.Changed) {
      const edit = btn("Edit", () => editStorage(profiles, p));
      edit.setAttribute("aria-label", "Edit destination " + p.Name);
      actions.append(edit);
      if (p.Root && !p.Accounts && !p.Groups) {
        const remove = btn("Remove", () => removeStorage(p), "link bad");
        remove.setAttribute("aria-label", "Remove destination " + p.Name);
        actions.append(remove);
      }
    }
    rows.append(
      div(
        "row storage-row",
        div("grow", el("strong", "", p.Name), el("small", "", stats)),
        el("span", p.Available ? "ok" : "bad", stateText),
        storageCapacity(p),
        actions,
      ),
    );
  }
  $("view").append(
    el("h2", "subhead", "Destinations"),
    rows,
    el(
      "p",
      "storage-note muted",
      "Local and SFTP capacity refers to the entire volume. An S3 budget applies separately to each repository. The strictest parent limit applies.",
    ),
  );
}
