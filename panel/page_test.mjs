// The page itself, with answers from an invented service. go test ./panel runs
// this file when Node.js is installed.
import assert from "node:assert/strict";
import fs from "node:fs";
import test from "node:test";
import { open } from "./dom_test.mjs";

const pages = JSON.parse(fs.readFileSync(process.env.PAGES, "utf8"));
const id = (c) => c.repeat(64);
const hours = (n) => new Date(Date.now() - n * 3600e3).toISOString();
const point = (c, age, more) => ({
  ID: id(c),
  Time: hours(age),
  Files: 1,
  Bytes: 5e9,
  Added: 1e6,
  Account: true,
  ...more,
});
const account = (Name, more) => ({
  Name,
  Domain: Name + ".example",
  Role: "Administrator",
  Destination: "LOCAL",
  Count: 1,
  Copies: [],
  Latest: point("a", 5),
  Full: point("a", 5),
  ...more,
});
const job = (more) => ({
  ID: id("1"),
  Action: "backup",
  State: "Running",
  Path: "",
  Result: "",
  Created: hours(1),
  Started: hours(1),
  Finished: "0001-01-01T00:00:00Z",
  ...more,
});
const plain = (text, status) =>
  new Response(text + "\n", { status, headers: { "Content-Type": "text/plain" } });
const login = (status) =>
  new Response("<!doctype html><title>Login</title>", { status, headers: { "Content-Type": "text/html" } });

// A service with these accounts. Replace single answers through the last value.
function service(accounts = [account("cedarstore"), account("labshop")], state = {}, answers = {}) {
  const told = {
    list: () => ({ Accounts: accounts }),
    status: () => ({
      Protection: { Copies: [] },
      State: { Points: [point("a", 5)], Jobs: [], Retention: {}, Monitor: {}, AlertEmail: "", ...state },
    }),
    storage: () => ({ Storage: { Profiles: [], Repositories: [] } }),
    ...answers,
  };
  return (request) => {
    if (!told[request.Action]) throw new Error("not expected: " + request.Action);
    return told[request.Action](request);
  };
}
async function start(lang, answer, options) {
  const page = open(pages[lang], answer, options);
  await page.settle();
  return page;
}
const text = (page, where = "#view") => page.document.querySelector(where).textContent;
const both = (name, run) => {
  for (const lang of ["en", "el"]) test(name + " (" + lang + ")", () => run(lang));
};

both("settings use the field names of the service", async (lang) => {
  const p = await start(lang, service(undefined, { MailRules: { Global: true } }, { policy: () => ({}) }));
  await p.run('load("cedarstore", "policy")');
  await p
    .button(JSON.parse(await p.run('JSON.stringify(t("save"))')), p.document.querySelector(".settings-save"))
    .click();
  await p.settle();
  const sent = p.requests.find((r) => r.Action === "policy");
  assert.deepEqual(sent.MailRules, { Defaults: false, Global: true, Mailbox: false });
  for (const field of Object.keys(sent)) assert.match(field, /^[A-Z][A-Za-z]+$/);
});

both("a backup offers the mail rules it holds", async (lang) => {
  const p = await start(lang, service());
  await p.run('load("cedarstore", "history")');
  assert.equal(await p.run("mailRuleChoice({ MailRules: { Global: true } }).length"), 1);
});

test("counts have the right form and the separators of the language", async () => {
  const en = await start("en", service()),
    el = await start("el", service());
  assert.equal(await en.run('t("backups_2", { count: 1 })'), "1 backup");
  assert.equal(await en.run('t("backups_2", { count: 1200 })'), "1,200 backups");
  assert.equal(await el.run('t("backups_2", { count: 1 })'), "1 αντίγραφο");
  assert.equal(await el.run('t("backups_2", { count: 1200 })'), "1.200 αντίγραφα");
  assert.equal(await el.run('t("days", { lockDays: 1 })'), "1 ημέρα");
  assert.equal(await el.run("uidText(1044)"), "UID 1044");
});
