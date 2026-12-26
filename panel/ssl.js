async function sslReview(point) {
  notice();
  const request = ++browseID;
  modal("lock", t("ssl_certificates"), el("p", "", t("checking_the_websites_on_this_account")));
  const { SSLSites = [] } = await api("sslSites", { ID: point.ID });
  if (request !== browseID || !$("dialog").open) return;
  if (!SSLSites.length) {
    modal("lock", t("ssl_certificates"), el("p", "", t("this_account_has_no_eligible_websites")));
    return;
  }
  async function inspect(target) {
    const seq = ++browseID;
    modal(
      "lock",
      t("compare_certificates"),
      el("p", "ssl-domain", t("checking_saved_keys_certificate_chains_and", { target })),
    );
    const { SSL } = await api("sslReview", { ID: point.ID, Target: target });
    if (seq !== browseID || !$("dialog").open) return;
    sslChoices(point, SSL, SSLSites.length > 1);
  }
  if (SSLSites.length === 1) return inspect(SSLSites[0]);
  const select = el("select", "");
  SSLSites.forEach((site) => select.append(new Option(site, site)));
  modal(
    "lock",
    t("ssl_certificates"),
    el("p", "modal-note", active.Name + " · " + when(point.Time)),
    el("label", "mail-field", t("website"), select),
    el("p", "", t("choose_a_current_website_to_compare")),
    div(
      "actions",
      btn(t("cancel"), () => $("dialog").close()),
      btn(t("compare_certificates"), () => inspect(select.value), "primary", "lock"),
    ),
  );
}

const sslExpired = (cert) => Date.parse(cert.NotAfter) < Date.now();
const sslEnd = (cert) =>
  sslExpired(cert)
    ? t("expired_2", { date: when(cert.NotAfter) })
    : t("expires", { date: when(cert.NotAfter) });

function sslSummary(label, cert) {
  if (!cert) return div("ssl-info", el("small", "", label), el("strong", "", t("no_installed_certificate")));
  return div(
    "ssl-info",
    el("small", "", label),
    el("strong", "", cert.Issuer || t("issuer_not_named")),
    el("small", sslExpired(cert) ? "bad" : "", sslEnd(cert)),
    el("code", "", t("sha_256") + " · " + cert.Fingerprint.slice(0, 12) + "…"),
    el(
      "details",
      "",
      el("summary", "", t("certificate_details")),
      el("small", "", t("valid_from", { date: when(cert.NotBefore) })),
      el("small", "", (cert.Names || []).join(", ")),
      el("small", "", t("sha_256_fingerprint")),
      el("code", "", cert.Fingerprint),
    ),
  );
}

function sslChoices(point, v, multiple) {
  const options = v.Options || [];
  const context = () => el("p", "ssl-domain modal-note", v.Target + " · " + when(point.Time));
  const back = multiple
    ? btn(t("other_website"), () => sslReview(point))
    : btn(t("close"), () => $("dialog").close());
  if (!options.length) {
    modal(
      "lock",
      t("no_matching_certificates"),
      context(),
      el("p", "", t("this_backup_contains_no_certificate_matching")),
      div("actions", back),
    );
    return;
  }
  let selected;
  const proceed = btn(t("review_installation"), () => confirm(selected), "primary", "arrow");
  proceed.disabled = true;
  const list = div("ssl-list");
  for (const cert of options) {
    const choice = el("input", "");
    choice.type = "radio";
    choice.name = "ssl-certificate";
    choice.disabled = !!cert.Issue;
    choice.onchange = () => {
      selected = cert;
      proceed.disabled = false;
    };
    const short = cert.Fingerprint.slice(0, 12);
    choice.setAttribute(
      "aria-label",
      t("certificate", { short }) +
        " · " +
        (cert.Issuer || t("unknown_issuer")) +
        " · " +
        sslEnd(cert) +
        " · " +
        (said(cert.Issue) || t("eligible")),
    );
    const label = el(
      "label",
      "ssl-pick",
      choice,
      el(
        "span",
        "",
        el("strong", "", cert.Issuer || t("issuer_not_named")),
        el("small", "", when(cert.NotAfter) + " · " + short),
      ),
      el("span", cert.Issue ? "muted" : "ok", said(cert.Issue) || t("eligible")),
    );
    list.append(label);
  }
  function show() {
    modal(
      "lock",
      t("compare_certificates"),
      context(),
      sslSummary(
        v.AutoSSL ? t("current_certificate") + " · " + t("autossl") : t("current_certificate"),
        v.Current,
      ),
      el("h3", "ssl-title", t("in_this_backup")),
      el("p", "muted", t("choose_a_certificate_by_issuer_expiry")),
      list,
      div("actions ssl-bottom", back, proceed),
    );
  }
  function confirm(cert) {
    const ack = el("input", "");
    ack.type = "checkbox";
    const install = btn(
      t("install_certificate"),
      () =>
        submit("restoreSSL", {
          ID: point.ID,
          Target: v.Target,
          SSL: { Revision: v.Revision, Fingerprint: cert.Fingerprint, Confirm: true },
        }),
      "primary",
      "lock",
    );
    install.disabled = true;
    ack.onchange = () => {
      install.disabled = !ack.checked;
    };
    const warnings = [];
    if (v.Current && Date.parse(v.Current.NotAfter) > Date.parse(cert.NotAfter))
      warnings.push(el("p", "bad", t("the_saved_certificate_expires_earlier_than")));
    if (v.AutoSSL) warnings.push(el("p", "bad", t("this_replaces_an_autossl_certificate_check")));
    modal(
      "lock",
      t("install_this_certificate"),
      context(),
      div("ssl-comparison", sslSummary(t("current"), v.Current), sslSummary(t("after_restore"), cert)),
      el("p", "ssl-domain", t("website_names") + " · " + v.Names.join(", ")),
      ...warnings,
      el(
        "p",
        "",
        v.UndoPossible ? t("undo_is_available_for_up_to_2") : t("this_installation_has_no_verified_undo"),
      ),
      el("p", "muted", t("thebackup_checks_https_on_this_server")),
      el(
        "label",
        "restore-option ssl-confirm",
        ack,
        t("i_approve_this_certificate_for", { target: v.Target }),
      ),
      div("actions ssl-bottom", btn(t("go_back"), show), install),
    );
  }
  show();
}

function undoSSL(job) {
  modal(
    "history",
    t("undo_ssl_restore_2"),
    el("p", "ssl-domain modal-note", job.Target + " · " + when(job.Finished)),
    el("p", "", t("reinstall_the_previous_certificate_using_the")),
    div(
      "actions",
      btn(t("cancel"), () => $("dialog").close()),
      btn(t("undo_ssl_restore"), () => submit("undoSSL", { ID: job.ID }), "primary", "history"),
    ),
  );
}
