const locationTypes = {
  sftp: "SFTP server or storage box",
  s3: "S3-compatible storage",
  local: "Folder on this server",
};
const storageKinds = { local: "This server", sftp: "SFTP", s3: "S3", b2: "Backblaze B2", azure: "Azure", gs: "Google Cloud" };

function storageKind(type = "") {
  return storageKinds[type.toLowerCase()] || type;
}
function field(value = "", type = "text") {
  const box = el("input", "");
  box.type = type;
  box.value = value;
  box.required = true;
  box.autocomplete = type === "password" ? "new-password" : "off";
  box.spellcheck = false;
  return box;
}

// Test the connection before anything is saved. The service uses the SFTP
// password once, to install its public key, and does not keep it.
function addLocation(current) {
  const account = active?.Held ? "" : active?.Name;
  const type = groupSelect(locationTypes, current?.Type || "sftp");
  const name = storageName(current?.Name || "");
  const host = field(),
    port = queueNumber(22, 1, 65535),
    user = field(),
    folder = field("thebackup"),
    password = field("", "password");
  password.required = false;
  const saved = current ? new URL(current.Address.slice(3)) : null;
  const [savedBucket, ...savedFolder] = saved ? saved.pathname.slice(1).split("/") : [""];
  const endpoint = field(saved?.host || ""),
    bucket = field(savedBucket),
    region = field("us-east-1"),
    prefix = field(savedFolder.join("/")),
    access = field(),
    secret = field("", "password");
  prefix.required = false;
  const local = field("/backup/thebackup");
  const label = (text, box, hint) => el("label", "", text, box, ...(hint ? [el("small", "muted", hint)] : []));
  const forms = {
    sftp: [
      div("field-pair", label("Server", host), label("Port", port)),
      el("small", "muted", "For a Hetzner storage box, use port 23."),
      label("User", user),
      label("Folder", folder, "Created if it does not exist. Start with / for an absolute path."),
      label("Password", password, "Used once to add TheBackup’s key to the server. It is not saved. Leave it empty if you add the key yourself."),
    ],
    s3: [
      label("Endpoint", endpoint, "For example s3.eu-central-1.amazonaws.com"),
      div("field-pair", label("Bucket", bucket), label("Region", region)),
      label("Folder in the bucket", prefix, "Optional"),
      label("Access key", access),
      label("Secret key", secret, "Both keys are stored on this server, readable by root only."),
    ],
    local: [
      label("Folder", local, "Use a separate disk if you can. Backups on this server are lost if the server is lost."),
    ],
  };
  for (const box of [type, name, endpoint, bucket, prefix]) box.disabled = !!current;
  const fields = div("storage-form");
  const review = div("location-review");
  const warning = el("p", "bad");
  warning.setAttribute("role", "alert");
  let fingerprint = "";
  const next = btn("", submitLocation, "primary");
  function reset() {
    fingerprint = "";
    review.replaceChildren();
    warning.textContent = "";
    next.textContent = type.value === "sftp" ? "Check server" : "Test and save";
  }
  type.onchange = () => {
    fields.replaceChildren(...forms[type.value]);
    reset();
  };
  host.oninput = port.oninput = reset;
  type.onchange();
  async function submitLocation() {
    const inputs = [name, ...fields.querySelectorAll("input")];
    if (inputs.some((box) => !box.disabled && !box.reportValidity())) return;
    const Location = {
      Name: name.value,
      Type: type.value,
      ...(type.value === "sftp"
        ? {
            Host: host.value.trim(),
            Port: port.valueAsNumber,
            User: user.value.trim(),
            Folder: folder.value.trim(),
          }
        : type.value === "s3"
          ? {
              Endpoint: endpoint.value.trim(),
              Bucket: bucket.value.trim(),
              Region: region.value.trim(),
              Folder: prefix.value.trim(),
              AccessKey: access.value.trim(),
              SecretKey: secret.value.trim(),
            }
          : { Path: local.value.trim() }),
    };
    warning.textContent = "";
    const text = next.textContent;
    next.textContent = "Connecting…";
    try {
      if (type.value === "sftp" && !fingerprint) {
        const { LocationCheck: found } = await api("probeLocation", { Location });
        fingerprint = found.Fingerprint;
        review.replaceChildren(
          el("h3", "", "Is this your server?"),
          el("p", "muted", "Compare this fingerprint with the one from your provider before you continue."),
          el("code", "", fingerprint),
          el(
            "details",
            "",
            el("summary", "", "Add the key yourself instead of using a password"),
            el("p", "muted", "Add this line to .ssh/authorized_keys on the server."),
            el("code", "", found.PublicKey),
          ),
        );
        next.textContent = "Yes, test and save";
        review.scrollIntoView({ block: "nearest" });
        return;
      }
      if (type.value === "sftp") Object.assign(Location, { Password: password.value, Fingerprint: fingerprint });
      await api("saveLocation", { Location });
    } catch (error) {
      warning.textContent = error.message;
      next.textContent = text;
      return;
    }
    await refreshStorage(current ? "Keys updated." : "Connection tested. " + Location.Name + " is ready to use.");
    if (current || !account || active?.Name !== account) return;
    const { Storage } = await api("storage");
    attachStorage(
      Storage.Profiles,
      Storage.Repositories.filter((r) => r.Account === account),
      Location.Name,
    );
  }
  modal(
    current ? "Update keys for " + current.Name : "Add save location",
    div("storage-form", label("Type", type), label("Name", name, "A short name, such as storagebox")),
    fields,
    review,
    warning,
    div(
      "actions",
      btn("Cancel", () => $("dialog").close()),
      next,
    ),
  );
}

function removeLocation(p) {
  modal(
    "Remove " + p.Name + "?",
    el("p", "", "TheBackup forgets this location. Files already stored there stay in place."),
    div(
      "actions",
      btn("Cancel", () => $("dialog").close()),
      btn(
        "Remove location",
        async () => {
          await api("removeLocation", { Destination: p.Name, Approval: p.Version });
          await refreshStorage("Location removed.");
        },
        "bad",
      ),
    ),
  );
}

// The first thing an administrator needs from Settings is where the data goes.
function savedTo(account) {
  const list = div("saved-list", el("p", "muted", "Reading storage settings…"));
  const advice = el("p", "saved-advice");
  api("storage", {}, account)
    .then(({ Storage }) => {
      if (!list.isConnected || active?.Name !== account) return;
      const stores = Storage.Repositories.filter((r) => r.Account === account);
      list.replaceChildren(
        ...stores.map((r) =>
          div(
            "saved-place",
            icon(r.Type === "local" ? "storage" : "vault"),
            div(
              "grow",
              el("strong", "", (r.Label ? "Copy · " + r.Label : "Main backup") + " · " + storageKind(r.Type)),
              el("code", "", r.Address),
            ),
          ),
        ),
      );
      const offsite = stores.some((r) => r.Type !== "local");
      advice.className = "saved-advice " + (offsite ? "ok" : "warn");
      advice.textContent = offsite
        ? "A copy is kept away from this server."
        : "Every backup is on this server. If the server is lost, these backups are lost too. Add a second copy elsewhere.";
      actions.replaceChildren(
        ...(active.Held
          ? []
          : [btn(stores.length > 1 ? "Add another copy" : "Add a second copy", () => attachStorage(Storage.Profiles, stores), offsite ? "" : "primary", "plus")]),
        btn("Manage storage", () => load(account, "storage"), "", "storage"),
      );
    })
    .catch((error) => {
      list.replaceChildren(el("p", "bad", error.message));
    });
  const actions = div("actions");
  return [list, advice, actions];
}
