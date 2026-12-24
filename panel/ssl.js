async function sslReview(point) {
  notice();
  const request = ++browseID;
  modal("SSL certificates", el("p", "", "Checking the websites on this account…"));
  const { SSLSites = [] } = await api("sslSites", { ID: point.ID });
  if (request !== browseID || !$("dialog").open) return;
  if (!SSLSites.length) {
    modal("SSL certificates", el("p", "", "This account has no eligible websites in cPanel."));
    return;
  }
  async function inspect(target) {
    const seq = ++browseID;
    modal(
      "Compare certificates",
      el("p", "ssl-domain", "Checking saved keys, certificate chains and local HTTPS for " + target + "…"),
    );
    const { SSL } = await api("sslReview", { ID: point.ID, Target: target });
    if (seq !== browseID || !$("dialog").open) return;
    sslChoices(point, SSL, SSLSites.length > 1);
  }
  if (SSLSites.length === 1) return inspect(SSLSites[0]);
  const select = el("select", "");
  SSLSites.forEach((site) => select.append(new Option(site, site)));
  modal(
    "SSL certificates",
    el("p", "", active.Name + " · " + when(point.Time)),
    el("label", "mail-field", "Website", select),
    el("p", "", "Choose a current website to compare its certificate with the backup."),
    div(
      "actions",
      btn("Cancel", () => $("dialog").close()),
      btn("Compare certificates", () => inspect(select.value), "primary", "lock"),
    ),
  );
}

function sslSummary(label, cert) {
  if (!cert) return div("ssl-info", el("small", "", label), el("strong", "", "No installed certificate"));
  const expired = Date.parse(cert.NotAfter) < Date.now();
  return div(
    "ssl-info",
    el("small", "", label),
    el("strong", "", cert.Issuer || "Issuer not named"),
    el("small", expired ? "bad" : "", (expired ? "Expired " : "Expires ") + when(cert.NotAfter)),
    el("code", "", "SHA-256 · " + cert.Fingerprint.slice(0, 12) + "…"),
    el(
      "details",
      "",
      el("summary", "", "Certificate details"),
      el("small", "", "Valid from " + when(cert.NotBefore)),
      el("small", "", (cert.Names || []).join(", ")),
      el("small", "", "SHA-256 fingerprint"),
      el("code", "", cert.Fingerprint),
    ),
  );
}

function sslChoices(point, v, multiple) {
  const options = v.Options || [];
  const context = () => el("p", "ssl-domain", v.Target + " · " + when(point.Time));
  const back = multiple
    ? btn("Other website", () => sslReview(point))
    : btn("Close", () => $("dialog").close());
  if (!options.length) {
    modal(
      "No matching certificates",
      context(),
      el(
        "p",
        "",
        "This backup contains no certificate matching this website and the account’s current names.",
      ),
      div("actions", back),
    );
    return;
  }
  let selected;
  const proceed = btn("Review installation", () => confirm(selected), "primary", "arrow");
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
      "Certificate " + short + " · " + (cert.Issuer || "Unknown issuer") + " · " + (cert.Issue || "Eligible"),
    );
    const label = el(
      "label",
      "ssl-pick",
      choice,
      el(
        "span",
        "",
        el("strong", "", cert.Issuer || "Issuer not named"),
        el("small", "", when(cert.NotAfter) + " · " + short),
      ),
      el("span", cert.Issue ? "muted" : "ok", cert.Issue || "Eligible"),
    );
    list.append(label);
  }
  function show() {
    modal(
      "Compare certificates",
      context(),
      sslSummary(v.AutoSSL ? "Current certificate · AutoSSL" : "Current certificate", v.Current),
      el("h3", "ssl-title", "In this backup"),
      el("p", "muted", "Choose a certificate by issuer, expiry date and fingerprint."),
      list,
      div("actions ssl-bottom", back, proceed),
    );
  }
  function confirm(cert) {
    const ack = el("input", "");
    ack.type = "checkbox";
    const install = btn(
      "Install certificate",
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
      warnings.push(el("p", "bad", "The saved certificate expires earlier than the current one."));
    if (v.AutoSSL)
      warnings.push(
        el("p", "bad", "This replaces an AutoSSL certificate. Check renewal settings afterwards."),
      );
    modal(
      "Install this certificate?",
      context(),
      div("ssl-comparison", sslSummary("Current", v.Current), sslSummary("After restore", cert)),
      el("p", "ssl-domain", "Website names · " + v.Names.join(", ")),
      ...warnings,
      el(
        "p",
        "",
        v.UndoPossible
          ? "Undo is available for up to 24 hours if cPanel retains the previous key and the certificate remains valid."
          : "This installation has no verified undo. Keep a working copy of the current certificate and key.",
      ),
      el(
        "p",
        "muted",
        "TheBackup checks HTTPS on this server. A CDN or external proxy can present a different certificate.",
      ),
      el("label", "restore-option ssl-confirm", ack, "I approve this certificate for " + v.Target + "."),
      div("actions ssl-bottom", btn("Go back", show), install),
    );
  }
  show();
}

function undoSSL(job) {
  modal(
    "Undo SSL restore?",
    el("p", "ssl-domain", job.Target + " · " + when(job.Finished)),
    el(
      "p",
      "",
      "Reinstall the previous certificate using the key held by cPanel. The undo stops if the current certificate changed or the previous certificate is no longer valid.",
    ),
    div(
      "actions",
      btn("Cancel", () => $("dialog").close()),
      btn("Undo SSL restore", () => submit("undoSSL", { ID: job.ID }), "primary", "history"),
    ),
  );
}
