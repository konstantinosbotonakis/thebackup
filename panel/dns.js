const dnsCount = (n) => n.toLocaleString() + (n === 1 ? " record set" : " record sets");
const dnsAction = (c) => (!c.Current?.length ? "Add" : c.Backup?.length ? "Replace" : "Remove");

async function dnsZones(point) {
  notice();
  const request = ++browseID;
  modal("DNS recovery", el("p", "", "Checking the domains on this account…"));
  const { Zones = [] } = await api("zones", { ID: point.ID });
  if (request !== browseID || !$("dialog").open) return;
  if (!Zones.length) {
    modal(
      "DNS recovery",
      el("p", "", "This backup contains no DNS zones for domains currently on this account."),
    );
    return;
  }
  async function compareZone(zone) {
    const seq = ++browseID;
    modal("Compare DNS records", el("p", "", "Reading " + zone + " from this backup and cPanel…"));
    const { DNS } = await api("dnsReview", { ID: point.ID, Target: zone });
    if (seq !== browseID || !$("dialog").open) return;
    dnsChoice(point, DNS);
  }
  if (Zones.length === 1) return compareZone(Zones[0]);
  const select = el("select", "");
  Zones.forEach((name) => select.append(new Option(name, name)));
  modal(
    "DNS recovery",
    el("p", "", active.Name + " · " + when(point.Time)),
    el("label", "mail-field", "Domain", select),
    div(
      "actions",
      btn("Cancel", () => $("dialog").close()),
      btn("Compare records", () => compareZone(select.value), "primary", "dns"),
    ),
  );
}

function dnsValues(label, records) {
  const col = div("dns-values", el("small", "", label));
  if (!records?.length) col.append(el("span", "muted", "No records"));
  for (const record of records || []) {
    const value = record.data
      .map((field) => (record.record_type === "TXT" ? JSON.stringify(field) : field))
      .join(" ");
    col.append(el("code", "", value), el("small", "", "TTL " + record.ttl + " s"));
  }
  return col;
}

function dnsChoice(point, dns) {
  const changes = dns.Changes || [];
  const context = () => el("p", "dns-context", dns.Zone + " · " + when(point.Time));
  const stats = el(
    "p",
    "muted",
    dns.Identical +
      " matching sets · " +
      dns.Protected +
      " managed records kept · Current serial " +
      dns.Serial,
  );
  if (!changes.length) {
    modal(
      "DNS records match",
      context(),
      stats,
      el("p", "", "All supported records already match this backup."),
    );
    return;
  }
  const picked = new Set();
  const search = el("input", "");
  search.type = "search";
  search.placeholder = "Find a name or type";
  search.setAttribute("aria-label", search.placeholder);
  const list = div("dns-list");
  const count = el("span", "muted");
  count.setAttribute("role", "status");
  const review = btn("Review changes", confirm, "primary", "arrow");
  const clear = btn(
    "Clear",
    () => {
      picked.clear();
      draw();
    },
    "link",
  );
  let visible = [];
  const missing = btn("Select missing", () => {
    for (const i of visible) if (!changes[i].Current?.length) picked.add(i);
    draw();
  });
  function update() {
    count.textContent = dnsCount(picked.size) + " selected";
    review.disabled = !picked.size || picked.size > 2500;
    if (picked.size > 2500) count.textContent = "Choose up to 2,500 sets at a time.";
  }
  function draw() {
    const filter = search.value.toLowerCase().trim();
    visible = [];
    const rows = document.createDocumentFragment();
    for (const [i, c] of changes.entries()) {
      if (!(c.Name + " " + c.Kind).toLowerCase().includes(filter)) continue;
      visible.push(i);
      const box = el("input", "");
      box.type = "checkbox";
      box.checked = picked.has(i);
      box.onchange = () => {
        if (box.checked) picked.add(i);
        else picked.delete(i);
        update();
      };
      const label = el(
        "label",
        "dns-pick",
        box,
        el("strong", "", c.Name + " " + c.Kind),
        el("span", !c.Backup?.length ? "bad" : c.Current?.length ? "muted" : "ok", dnsAction(c)),
      );
      const details = div("dns-pair", dnsValues("Current", c.Current), dnsValues("Backup", c.Backup));
      details.id = "dns-pair-" + i;
      box.setAttribute("aria-describedby", details.id);
      rows.append(div("dns-set", label, details));
    }
    if (!visible.length) rows.append(el("p", "", "No changed records match this search."));
    list.replaceChildren(rows);
    update();
  }
  function show() {
    modal(
      "Compare DNS records",
      context(),
      stats,
      el(
        "p",
        "",
        "Each selection restores all values for that name and type. Unselected records stay as they are.",
      ),
      div("dns-tools", search, missing, clear),
      list,
      div("actions dns-bottom", count, review),
    );
    draw();
  }
  function confirm() {
    const groups = [...picked].sort((a, b) => a - b);
    const rows = div("dns-list");
    const overwrite = groups.some((i) => changes[i].Current?.length);
    for (const i of groups) {
      const c = changes[i];
      rows.append(
        div(
          "dns-set",
          el("strong", c.Backup?.length ? "" : "bad", dnsAction(c) + " · " + c.Name + " " + c.Kind),
          div("dns-pair", dnsValues("Current", c.Current), dnsValues("After restore", c.Backup)),
        ),
      );
    }
    const save = btn(
      "Restore DNS",
      () =>
        submit("restoreDNS", {
          ID: point.ID,
          Target: dns.Zone,
          Overwrite: overwrite,
          DNS: { Revision: dns.Revision, Groups: groups },
        }),
      "primary",
      "dns",
    );
    const ack = el("input", "");
    ack.type = "checkbox";
    ack.onchange = () => {
      save.disabled = !ack.checked;
    };
    save.disabled = overwrite;
    modal(
      "Restore " + dnsCount(groups.length) + "?",
      context(),
      el(
        "p",
        "",
        "Changes affect this cPanel zone. If another provider hosts your public DNS, update it separately. The restore stops if the zone has changed.",
      ),
      rows,
      ...(overwrite
        ? [el("label", "restore-option", ack, "I confirm the replacements or removals shown above.")]
        : []),
      div("actions", btn("Go back", show), save),
    );
  }
  search.oninput = draw;
  show();
}

function undoDNS(job) {
  modal(
    "Undo DNS restore?",
    el("p", "dns-context", job.Target + " · " + when(job.Finished)),
    el(
      "p",
      "",
      "Return the affected records to their previous values. The undo stops if the zone has changed since this restore.",
    ),
    div(
      "actions",
      btn("Cancel", () => $("dialog").close()),
      btn("Undo DNS restore", () => submit("undoDNS", { ID: job.ID }), "primary", "history"),
    ),
  );
}
