// Every visible text lives in panel/i18n. The page carries the chosen language.
const language = document.documentElement.lang;
const locale = { el: "el-GR", en: "en-GB" }[language];
// "one backup|many backups" follows the first number, and numbers are written
// the way the language does it. Pass an identifier as text to keep it as it is.
const t = (key, values = {}) => {
  const [one, many = one] = texts[key].split("|");
  const form = Object.values(values).find(Number.isFinite) === 1 ? one : many;
  return form.replace(/\{(\w+)\}/g, (_, name) =>
    Number.isFinite(values[name]) ? values[name].toLocaleString(locale) : values[name],
  );
};
const amount = (n, unit) => n.toLocaleString(locale, { style: "unit", unit, unitDisplay: "long" });

// Customers choose file names. A hidden character must not make a name look
// like a different one.
const plainName = (name) => name.replace(/[\p{Cc}\u061c\u200e\u200f\u202a-\u202e\u2066-\u2069]/gu, "�");

// The service writes its messages in English. A message without a translation
// stays exactly as it came, so the real reason is never lost.
const literally = (part) => part.replace(/[\\^$.*+?()[\]{}|]/g, "\\$&");
const servicePatterns = Object.entries(serviceTexts)
  .filter(([message]) => message.includes("{}"))
  .map(([message, text]) => [new RegExp("^" + message.split("{}").map(literally).join("(.+)") + "$"), text]);
function said(message) {
  return message
    ?.split("\n")
    .map((line) => {
      if (Object.hasOwn(serviceTexts, line)) return serviceTexts[line];
      for (const [pattern, text] of servicePatterns) {
        const found = line.match(pattern);
        if (found) return found.slice(1).reduce((out, part) => out.replace("{}", () => said(part)), text);
      }
      return line;
    })
    .join("\n");
}

for (const node of document.querySelectorAll("[data-text]")) node.textContent = t(node.dataset.text);
for (const node of document.querySelectorAll("[data-label]")) node.ariaLabel = t(node.dataset.label);

// Changing the language loads the page again. The frame around it reads the
// saved choice on the next visit.
const languageButton = document.getElementById("language");
const otherLanguage = language === "el" ? "en" : "el";
languageButton.textContent = t("other_language_short");
languageButton.title = t("other_language");
languageButton.ariaLabel = t("other_language_short") + " · " + t("other_language");
languageButton.lang = otherLanguage;
languageButton.onclick = () => {
  try {
    localStorage.setItem("thebackup.language", otherLanguage);
  } catch {
    // Storage can be blocked. The choice then lasts until the next visit.
  }
  location.search = "?view=panel&lang=" + otherLanguage;
};
