const dnsCount = (n) => t("record_sets", { n });
const dnsAction = (c) => (!c.Current?.length ? t("add_2") : c.Backup?.length ? t("replace") : t("remove_2"));

async function dnsZones(point) {
  notice();
  const request = ++browseID;
  modal("dns", t("dns_recovery"), el("p", "", t("checking_the_domains_on_this_account")));
  const { Zones = [] } = await api("zones", { ID: point.ID });
  if (request !== browseID || !$("dialog").open) return;
  if (!Zones.length) {
    modal("dns", t("dns_recovery"), el("p", "", t("this_backup_contains_no_dns_zones")));
    return;
  }
  async function compareZone(zone) {
    const seq = ++browseID;
    modal("dns", t("compare_dns_records"), el("p", "", t("reading_from_this_backup_and_cpanel", { zone })));
    const { DNS } = await api("dnsReview", { ID: point.ID, Target: zone });
    if (seq !== browseID || !$("dialog").open) return;
    dnsChoice(point, DNS);
  }
  if (Zones.length === 1) return compareZone(Zones[0]);
  const select = el("select", "");
  Zones.forEach((name) => select.append(new Option(name, name)));
  modal(
    "dns",
    t("dns_recovery"),
    el("p", "modal-note", active.Name + " · " + when(point.Time)),
    el("label", "mail-field", t("domain"), select),
    div(
      "actions",
      btn(t("cancel"), () => $("dialog").close()),
      btn(t("compare_records"), () => compareZone(select.value), "primary", "dns"),
    ),
  );
}

function dnsValues(label, records) {
  const col = div("dns-values", el("small", "", label));
  if (!records?.length) col.append(el("span", "muted", t("no_records")));
  for (const record of records || []) {
    const value = record.data
      .map((field) => (record.record_type === "TXT" ? JSON.stringify(field) : field))
      .join(" ");
    col.append(el("code", "", value), el("small", "", t("ttl_s", { ttl: String(record.ttl) })));
  }
  return col;
}

function dnsChoice(point, dns) {
  const changes = dns.Changes || [];
  const context = () => el("p", "dns-context modal-note", dns.Zone + " · " + when(point.Time));
  const stats = el(
    "p",
    "muted",
    t("matching_sets", { identical: dns.Identical }) +
      " · " +
      t("managed_records_kept", { protected: dns.Protected }) +
      " · " +
      t("current_serial", { serial: String(dns.Serial) }) +
      (dns.Skipped ? " · " + t("dns_sets_skipped", { records: dnsCount(dns.Skipped) }) : ""),
  );
  if (!changes.length) {
    modal(
      "check",
      t("dns_records_match"),
      context(),
      stats,
      el("p", "", t("all_supported_records_already_match_this")),
    );
    return;
  }
  const picked = new Set();
  const search = el("input", "");
  search.type = "search";
  search.placeholder = t("find_a_name_or_type");
  search.setAttribute("aria-label", search.placeholder);
  const list = div("dns-list");
  const count = el("span", "muted");
  count.setAttribute("role", "status");
  const review = btn(t("review_changes"), confirm, "primary", "arrow");
  const clear = btn(
    t("clear"),
    () => {
      picked.clear();
      draw();
    },
    "link",
  );
  let visible = [];
  const missing = btn(t("select_missing"), () => {
    for (const i of visible) if (!changes[i].Current?.length) picked.add(i);
    draw();
  });
  function update() {
    count.textContent = t("selected_3", { records: dnsCount(picked.size) });
    review.disabled = !picked.size || picked.size > 2500;
    if (picked.size > 2500) count.textContent = t("choose_up_to_2_500_sets");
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
      const details = div("dns-pair", dnsValues(t("current"), c.Current), dnsValues(t("backup"), c.Backup));
      details.id = "dns-pair-" + i;
      box.setAttribute("aria-describedby", details.id);
      rows.append(div("dns-set", label, details));
    }
    if (!visible.length) rows.append(el("p", "", t("no_changed_records_match_this_search")));
    list.replaceChildren(rows);
    update();
  }
  function show() {
    modal(
      "dns",
      t("compare_dns_records"),
      context(),
      stats,
      el("p", "", t("each_selection_restores_all_values_for")),
      div("dns-tools", search, missing, clear),
      list,
      div("actions dns-bottom", count, review),
    );
    draw();
  }
  function confirm() {
    const groups = [...picked].sort((a, b) => a - b);
    const rows = div("dns-list");
    rows.tabIndex = 0;
    const overwrite = groups.some((i) => changes[i].Current?.length);
    for (const i of groups) {
      const c = changes[i];
      rows.append(
        div(
          "dns-set",
          el("strong", c.Backup?.length ? "" : "bad", dnsAction(c) + " · " + c.Name + " " + c.Kind),
          div("dns-pair", dnsValues(t("current"), c.Current), dnsValues(t("after_restore"), c.Backup)),
        ),
      );
    }
    const save = btn(
      t("restore_dns"),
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
      "dns",
      t("restore_2", { records: dnsCount(groups.length) }),
      context(),
      el("p", "", t("changes_affect_this_cpanel_zone_if")),
      rows,
      ...(overwrite ? [el("label", "restore-option", ack, t("i_confirm_the_replacements_or_removals"))] : []),
      div("actions", btn(t("go_back"), show), save),
    );
  }
  search.oninput = draw;
  show();
}

function undoDNS(job) {
  modal(
    "history",
    t("undo_dns_restore_2"),
    el("p", "dns-context modal-note", job.Target + " · " + when(job.Finished)),
    el("p", "", t("return_the_affected_records_to_their")),
    div(
      "actions",
      btn(t("cancel"), () => $("dialog").close()),
      btn(t("undo_dns_restore"), () => submit("undoDNS", { ID: job.ID }), "primary", "history"),
    ),
  );
}
