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
// What the service finds in a folder without a rename.
const nameOf = (request) => request.Path.replace("thebackup-", "");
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
  // Greek verbs follow the first number as well.
  for (const [call, one, many] of [
    ['"of_finished", { finished: N, queued: 4 }', "ολοκληρώθηκε", "ολοκληρώθηκαν"],
    ['"of_queued_check_activity_on_each", { queued: N, count: 4 }', "μπήκε", "μπήκαν"],
    ['"of_saved_review_the_paths_on", { count: N, count2: 4 }', "Αποθηκεύτηκε", "Αποθηκεύτηκαν"],
    ['"of_activated_review_expiry_separately_and", { count: N, count2: 4 }', "Ενεργοποιήθηκε", "Ενεργοποιήθηκαν"],
    ['"of_included_now", { count: N, count2: 4 }', "περιλαμβάνεται", "περιλαμβάνονται"],
    ['"verified", { routes: N }', "Επαληθεύτηκε", "Επαληθεύτηκαν"],
  ])
    for (const [n, verb] of [[1, one], [0, many], [3, many]])
      assert.match(await el.run(`t(${call.replace("N", n)})`), new RegExp(verb + "(?=[ .]|$)"));
});

const say = (page, key) => page.run(`t("${key}")`);
const press = async (page, key, within) => {
  const label = await say(page, key);
  const button = page.button(label, within);
  assert.ok(button, "no button " + label);
  button.click();
  await page.settle();
};

both(
  "a lost connection is said in the language of the page, and the page goes on by itself",
  async (lang) => {
    let down = false;
    const answer = service(undefined, { Jobs: [job()] });
    const p = await start(lang, (request) => {
      if (down) throw new TypeError("Failed to fetch");
      return answer(request);
    });
    await p.run('load("cedarstore", "activity")');
    down = true;
    await p.wait();
    assert.ok(text(p, "#notice").startsWith(await say(p, "no_connection")));
    down = false;
    await p.wait();
    assert.equal(text(p, "#notice"), "");
  },
);

for (const status of [200, 401, 403])
  both("the sign-in page of cPanel is not an answer (" + status + ")", async (lang) => {
    const p = await start(lang, service(undefined, {}, { backup: () => login(status) }));
    await p.run('load("cedarstore", "history")');
    p.run('confirmTask("backup")');
    await press(p, "start_backup");
    const box = p.document.querySelector("#dialog .window-problem");
    assert.ok(box.textContent.startsWith(await say(p, "signed_out")));
    await press(p, "sign_in_again", box);
    assert.equal(p.page.reloaded, true);
  });

test("a refused request keeps the window and what somebody typed", async () => {
  const p = await start("en", service(undefined, {}, { annotate: () => plain("the backup is busy", 409) }));
  await p.run('load("cedarstore", "history")');
  await p.run("annotate(state.Points[0])");
  const note = p.document.querySelector("#body input");
  note.value = "before the move";
  await press(p, "save");
  assert.equal(p.document.querySelector("#dialog").open, true);
  assert.equal(p.document.querySelector("#body input").value, "before the move");
  assert.match(text(p, "#body .window-problem"), /the backup is busy/);
  assert.equal(p.button("Save").getAttribute("aria-disabled"), null);
});

test("a window that cannot load says why and can be closed", async () => {
  const p = await start(
    "en",
    service(undefined, {}, { mailboxes: () => plain("the storage is unavailable", 503) }),
  );
  await p.run('load("cedarstore", "history")');
  p.run("mailboxes(state.Points[0]).catch(report)");
  await p.settle();
  assert.match(text(p, "#body"), /the storage is unavailable/);
  assert.equal(p.document.querySelector("#body .skeleton"), null);
  await press(p, "close", p.document.querySelector("#body"));
  assert.equal(p.document.querySelector("#dialog").open, false);
});

test("a double click sends one request", async () => {
  const p = await start("en", service(undefined, {}, { backup: () => ({ State: { Jobs: [] } }) }));
  await p.run('load("cedarstore", "history")');
  await p.run('confirmTask("backup")');
  const button = p.button("Start backup");
  button.click();
  button.click();
  await p.settle();
  assert.equal(p.requests.filter((r) => r.Action === "backup").length, 1);
});

test("a running job asks only for its own account, and not behind a hidden page", async () => {
  const jobs = [job()];
  const p = await start("en", service(undefined, { Jobs: jobs }));
  await p.run('load("cedarstore", "history")');
  p.requests.length = 0;
  await p.wait();
  assert.deepEqual(
    p.requests.map((r) => r.Action),
    ["status"],
  );
  p.document.hidden = true;
  await p.wait();
  assert.equal(p.requests.length, 1);
  p.document.hidden = false;
  jobs[0] = job({ State: "Completed", Finished: hours(0) });
  await p.wait();
  assert.deepEqual(
    p.requests.map((r) => r.Action),
    ["status", "status", "status", "list"],
  );
  assert.equal(p.timers.size, 0);
});

test("an answer that arrives late does not take somebody back", async () => {
  let go;
  let slow = false;
  const answer = service();
  const p = await start("en", async (request) => {
    if (slow && request.Action === "list") await new Promise((next) => (go = next));
    return answer(request);
  });
  await p.run('load("cedarstore", "activity")');
  slow = true;
  p.run("load().catch(report)");
  await p.settle();
  await press(p, "backups", p.document.querySelector("#nav"));
  go();
  await p.settle();
  assert.equal(await p.run("tab"), "history");
});

test("a thousand accounts appear in parts, and their domain finds them", async () => {
  const all = Array.from({ length: 1000 }, (_, i) =>
    account("user" + i, { Domain: "shop-" + i + ".example" }),
  );
  const p = await start("en", service(all));
  await p.run('load("user0", "accounts")');
  assert.equal(p.document.querySelectorAll(".account-row").length, 100);
  await p.run("(shownAccounts = 100, 0)");
  p.button("Show more accounts (900)").click();
  await p.settle();
  assert.equal(p.document.querySelectorAll(".account-row").length, 200);
  const find = p.document.querySelector("#view input");
  find.value = "SHOP-777.";
  find.oninput();
  assert.deepEqual(
    p.document.querySelectorAll(".account-row strong").map((n) => n.textContent)[0],
    "user777",
  );
  assert.equal(p.document.querySelectorAll(".account-row").length, 1);
});

test("first backups are followed until the queue is empty", async () => {
  let queue = [{ Account: "newshop", Job: job() }];
  const accounts = [account("cedarstore")];
  const p = await start(
    "en",
    service(
      accounts,
      {},
      {
        accountChoices: () => ({
          GroupProfiles: { local: "p" },
          Choices: { Accounts: [{ Name: "newshop", Domain: "newshop.example" }] },
        }),
        storage: () => ({
          Storage: { Profiles: [{ Name: "local", Type: "local", Available: true }], Repositories: [] },
        }),
        switchOn: () => (accounts.push(account("newshop")), {}),
        queue: () => ({ Queue: { Items: queue, Limits: {} } }),
      },
    ),
  );
  await p.run('load("cedarstore", "accounts")');
  p.run('chooseAccounts("newshop").catch(report)');
  await p.settle();
  for (const key of ["continue", "continue", "begin"]) await press(p, key, p.document.querySelector("#body"));
  await p.wait();
  assert.match(text(p, "#body"), new RegExp(await say(p, "step_copying")));
  queue = null;
  await p.wait();
  assert.match(text(p, "#body"), /2 accounts have backups/);
});

test("the back button goes one page or one question back", async () => {
  const p = await start("en", service());
  await p.run('load("cedarstore", "history")');
  await press(p, "activity", p.document.querySelector("#nav"));
  await p.back();
  assert.equal(await p.run("tab"), "history");

  const mine = service([account("cedarstore", { Role: "Account" })], { MailRecovery: true });
  const c = await start("en", mine);
  await c.run('answer({ part: "files" })');
  await c.run("answer({ point: state.Points[0].ID })");
  await c.back();
  assert.equal(text(c, ".ask h2"), await say(c, "from_when"));
  await c.back();
  assert.equal(text(c, ".ask h2"), await say(c, "what_do_you_want_back"));
});

both("an empty mailbox is not offered as ready", async (lang) => {
  const mine = [
    job({
      Action: "prepareMail",
      State: "Completed",
      Path: "homedir/mail/cedarstore.example/info",
      Finished: hours(0),
    }),
  ];
  const p = await start(
    lang,
    service([account("cedarstore", { Role: "Account" })], { MailRecovery: true, Jobs: mine }),
  );
  await p.run(
    `(saveAsk({ account: "cedarstore", part: "email", job: "${id("1")}", goal: "merge" }), render())`,
  );
  assert.equal(text(p, ".ask h2"), await say(p, "this_mailbox_was_empty"));
});

test("names from the service stay text and show hidden characters", async () => {
  const name = "<img src=x onerror=alert(1)>\u202egpj.exe";
  const p = await start(
    "en",
    service(
      undefined,
      {},
      { browse: () => ({ Entries: [{ Name: name, Type: "file", Size: 1, Path: "/homedir/x" }] }) },
    ),
  );
  await p.run('load("cedarstore", "history")');
  p.run('browse(state.Points[0], "homedir")');
  await p.settle();
  assert.match(text(p, "#files strong"), /^<img src=x onerror=alert\(1\)>\ufffdgpj\.exe$/);
});

both("a file that needs its whole folder says so and has no buttons", async (lang) => {
  const entry = (Name, more) => ({ Name, Type: "file", Size: 1, Path: "/homedir/" + Name, ...more });
  const Entries = [
    entry("back\\slash"),
    entry("\ufffd\ufffd.jpg", { WholeFolder: true }),
    entry("\ufffd", { Type: "dir", WholeFolder: true }),
  ];
  const p = await start(lang, service(undefined, {}, { browse: () => ({ Entries }) }));
  await p.run('load("cedarstore", "history")');
  p.run('browse(state.Points[0], "homedir")');
  await p.settle();
  const rows = p.document.querySelectorAll("#files .row");
  assert.deepEqual(
    rows.map((row) => row.querySelectorAll("button").length),
    [2, 0, 0],
  );
  const note = await say(p, "comes_back_with_its_folder");
  assert.deepEqual(
    rows.map((row) => row.textContent.includes(note)),
    [false, true, true],
  );
});

test("changed settings are not dropped without a word", async () => {
  const p = await start("en", service());
  await p.run('load("cedarstore", "policy")');
  const form = p.document.querySelector(".settings-form");
  const email = form.querySelectorAll("input").find((n) => n.type === "email");
  email.value = "admin@example.test";
  form.oninput({ target: email });
  await press(p, "backups", p.document.querySelector("#nav"));
  assert.equal(await p.run("tab"), "policy");
  await press(p, "leave_without_saving");
  assert.equal(await p.run("tab"), "history");

  await p.run('load("cedarstore", "policy")');
  const again = p.document.querySelector(".settings-form");
  again.querySelectorAll("input").find((n) => n.type === "email").value = "admin@example.test";
  again.oninput({ target: again });
  await p.back();
  assert.equal(await p.run("tab"), "policy");
  await press(p, "leave_without_saving");
  assert.equal(await p.run("tab"), "history");
});

test("an error without a reason still says something", async () => {
  const p = await start("en", service(undefined, {}, { backup: () => plain("", 500) }));
  await p.run('load("cedarstore", "history")');
  await p.run('api("backup").catch(report)');
  assert.match(text(p, "#notice"), /Request failed \(500\)/);
});

both("a suspended account says so and offers no backup", async (lang) => {
  const parked = account("parkedshop", { Suspended: true, Failed: true });
  const p = await start(lang, service([account("cedarstore"), parked], { Protection: { Old: true } }));
  const paused = await say(p, "suspended_backups_paused");
  await p.run('load("parkedshop", "accounts")');
  const rows = p.document.querySelectorAll(".account-row");
  assert.ok(!rows[0].textContent.includes(paused));
  assert.ok(rows[1].textContent.includes(paused));
  await p.run('load("parkedshop", "history")');
  assert.ok(text(p).includes(paused));
  assert.ok(text(p).includes(await say(p, "suspended_what_happens")));
  assert.equal(p.button(await say(p, "back_up_now"), p.document.querySelector("#view")), undefined);
  await p.run('load("parkedshop", "policy")');
  assert.ok(text(p, ".off-note").includes(paused));
});

both("an account with damaged files is explained and cannot be used", async (lang) => {
  const broken = { Name: "brokenshop", Role: "Administrator", Damaged: true };
  const refused = (request) =>
    request.Action === "status" && request.Account === "brokenshop" && plain("access denied", 403);
  const answer = service([broken, account("cedarstore")]);
  const p = await start(lang, (request) => refused(request) || answer(request));
  assert.equal(await p.run("active.Name"), "cedarstore");
  const label = await say(p, "damaged_account");
  await p.run('load("brokenshop", "accounts")');
  const [row, other] = p.document.querySelectorAll(".account-row");
  assert.ok(row.textContent.includes(label) && !other.textContent.includes(label));
  assert.equal(row.querySelector("input").disabled, true);
  for (const tab of ["history", "activity", "policy", "plans"]) {
    await p.run(`load("brokenshop", "${tab}")`);
    assert.equal(text(p, "#notice"), "");
  }
  await p.run('load("brokenshop", "history")');
  assert.ok(text(p).includes(await say(p, "damaged_what_to_do")));
  assert.equal(p.button(await say(p, "back_up_now"), p.document.querySelector("#view")), undefined);
});

both("the vault names the account it cannot save", async (lang) => {
  const Problem = "The vault cannot be saved while the files of these accounts cannot be read: brokenshop";
  const Vault = { Configured: true, Status: "Failed", Schedule: "", LastAttempt: hours(1), Problem };
  const p = await start(lang, service(undefined, {}, { vaultStatus: () => ({ Vault }) }));
  await p.run('load("cedarstore", "vault")');
  await p.settle();
  assert.match(text(p), /brokenshop/);
  if (lang === "el") assert.ok(!text(p).includes("The vault cannot"));
});

both("a download that fails says why, and a sign-in that is missing is asked for", async (lang) => {
  let reply = () => ({}),
    list = () => ({ Accounts: [account("cedarstore")] });
  const p = await start(lang, service(undefined, {}, { form: () => reply(), list: () => list() }));
  await p.run('load("cedarstore", "history")');
  const fetch = async () => {
    await p.run(`download("${id("1")}")`);
    return text(p, "#notice");
  };
  assert.equal(await fetch(), "");
  const gone = "This download is no longer available. Refresh the page and start it again.";
  reply = () => plain(gone, 404);
  const shown = await fetch();
  assert.ok(shown.includes(await p.run(`said("${gone}")`)));
  if (lang === "el") assert.ok(!shown.includes("no longer"));
  reply = () => login(200);
  assert.ok((await fetch()).includes(await say(p, "download_failed")));
  list = () => login(200);
  assert.ok((await fetch()).includes(await say(p, "signed_out")));
});

both("a download without a valid code asks for the code", async (lang) => {
  const Security = { Enrolled: true, Verified: false, Actor: "root", Admin: true };
  let locked = false;
  const list = () =>
    locked ? Response.json({ Security }, { status: 428 }) : { Accounts: [account("cedarstore")] };
  const p = await start(lang, service(undefined, {}, { form: () => plain("Refresh to continue.", 428), list }));
  await p.run('load("cedarstore", "history")');
  const title = await say(p, "verify_your_identity");
  assert.ok(!p.document.body.textContent.includes(title));
  locked = true;
  await p.run(`download("${id("1")}")`);
  assert.ok(p.document.body.textContent.includes(title));
  assert.equal(text(p, "#notice"), "");
});

const swapped = (more) =>
  job({
    ID: id("5"),
    Action: "restoreDatabase",
    State: "Completed",
    PrepareSwap: true,
    Path: "mysql/cedar_shop.sql",
    Result: "cedar_tb123456789abc",
    Finished: hours(1),
    Point: id("a"),
    ...more,
  });

both("a replacement names the risk of the old table format only where there is one", async (lang) => {
  let OneByOne = true;
  const Swap = { Engine: "mysql", Live: "cedar_shop", Copy: "cedar_tb123456789abc", Revision: id("6") };
  const answers = {
    databaseSwapReview: () => ({ Swap: { ...Swap, CurrentTables: 2, RestoredTables: 2, OneByOne } }),
  };
  const p = await start(lang, service(undefined, { Jobs: [swapped({ CanSwap: true })] }, answers));
  await p.run('load("cedarstore", "activity")');
  const risk = await say(p, "risk_one_by_one");
  await p.run("reviewDatabaseSwitch(state.Jobs[0], false)");
  assert.ok(text(p, "#dialog").includes(risk));
  OneByOne = undefined;
  await p.run("reviewDatabaseSwitch(state.Jobs[0], false)");
  assert.ok(text(p, "#dialog").includes(await say(p, "risk_versions")));
  assert.ok(!text(p, "#dialog").includes(risk));
});

// What a customer reads when the newest job is over.
const outcome = async (page) => {
  await page.run(`(() => {
    const box = document.createElement("div");
    document.body.append(box);
    box.id = "finished";
    followed(box, state.Jobs[0]);
  })()`);
  return text(page, "#finished");
};

both("a replacement of damaged data does not promise an undo", async (lang) => {
  const Problem =
    "The replacement is complete. The previous data had a damaged table, so there is no undo. It is still in the second database.";
  const done = swapped({
    Action: "restoreDatabaseInPlace",
    PrepareSwap: false,
    Target: "cedar_shop",
    Problem,
  });
  const customer = account("cedarstore", { Role: "Account" });
  const p = await start(lang, service([customer], { Jobs: [done] }));
  const shown = await outcome(p);
  assert.ok(shown.includes(await p.run(`said(${JSON.stringify(Problem)})`)));
  assert.ok(!shown.includes(await say(p, "check_your_site_undo_possible")));
  if (lang === "el") assert.ok(!shown.includes("damaged"));
});

both("customers read how long replaced files are kept", async (lang) => {
  const done = job({ Action: "applyFiles", State: "Completed", Finished: hours(0) });
  const p = await start(lang, service([account("cedarstore", { Role: "Account" })], { Jobs: [done] }));
  assert.match(await outcome(p), /\b30\b/);
  for (const key of ["you_decide_before_anything_changes", "replaced_files_are_kept"])
    assert.match(await say(p, key), /\b30\b/);
});

both("new keys for a bucket keep its region", async (lang) => {
  const bucket = { Name: "bucket", Type: "s3", Region: "eu-central-1", Address: "s3:https://s3.example.test/shop" };
  const p = await start(lang, service(undefined, {}, { saveLocation: () => ({}) }));
  await p.run(`addLocation({ current: ${JSON.stringify(bucket)} })`);
  const [access, secret] = p.document.querySelectorAll("#dialog input");
  access.value = "key";
  secret.value = "secret";
  await press(p, "connect");
  const sent = p.requests.find((r) => r.Action === "saveLocation").Location;
  assert.equal(sent.AccessKey + "/" + sent.SecretKey + "/" + sent.Bucket, "key/secret/shop");
  assert.equal(sent.Region, "eu-central-1");
});

test("settings are saved with the version that the form started from", async () => {
  let version = "a";
  const answer = service(undefined, {}, { policy: (r) => (r.Version === version ? {} : plain("changed", 409)) });
  const p = await start("en", async (request) => {
    const reply = await answer(request);
    return request.Action === "status" ? { ...reply, SettingsVersion: version } : reply;
  });
  await p.run('load("cedarstore", "policy")');
  version = "b"; // Another tab saves, and this one hears about it in the background.
  await p.run('api("status").then(takeState)');
  const save = () => press(p, "save", p.document.querySelector(".settings-save"));
  await save();
  assert.match(text(p, "#notice"), /changed/);
  await press(p, "refresh", p.document.querySelector("#notice"));
  await save();
  assert.match(text(p, "#notice"), /Settings saved/i);
});

both("bringing accounts back asks for the restore conditions once", async (lang) => {
  const Items = [
    { ID: "one", Text: "Tell the customer first." },
    { ID: "two", Text: "Check the DNS." },
  ];
  const sent = [];
  let asked = Items;
  const names = ["cedarstore", "labshop"];
  const p = await start(
    lang,
    service(undefined, {}, {
      restoreConditions: () => ({ Conditions: { Items: [...Items, { ID: "off", Text: "Old", Disabled: true }] } }),
      readFound: (r) => ({ Found: [{ Name: nameOf(r), Points: [point("a", 5)] }] }),
      bringBack: (r) => {
        sent.push(r);
        if (r.Acceptance) return {};
        return Response.json({ Ticket: "for " + r.Account, Expires: hours(-1), Items: asked }, { status: 428 });
      },
    }),
  );
  const open = async () => {
    const found = JSON.stringify(names.map((Name) => ({ Name, Folder: "thebackup-" + Name })));
    await p.run(`pickAccounts({ element: div(""), phase() {} }, "box", ${found}, () => {})`);
    await press(p, "continue", p.document.querySelector("#body"));
  };
  await open();
  const body = p.document.querySelector("#body");
  assert.match(text(p, "#body"), /Tell the customer first/);
  assert.ok(!text(p, "#body").includes("Old"));
  assert.equal(p.button(await say(p, "bring_accounts_back"), body).disabled, true);
  for (const box of body.querySelectorAll(".condition-check input")) await box.click();
  await press(p, "bring_accounts_back", body);
  const answered = sent.filter((r) => r.Acceptance);
  assert.deepEqual(answered.map((r) => r.Acceptance), names.map((name) => ({ Ticket: "for " + name, Accepted: ["one", "two"] })));

  // Another administrator changes them after the answer. Nothing is accepted unseen.
  sent.length = 0;
  asked = [{ ID: "three", Text: "New" }];
  await open();
  for (const box of body.querySelectorAll(".condition-check input")) await box.click();
  await press(p, "bring_accounts_back", body);
  assert.ok(sent.length === 2 && !sent.some((r) => r.Acceptance));
  assert.ok(text(p, "#body").includes(await say(p, "review_all_restore_conditions_before_continuing")));
});

// The customer of one account, with the usual permissions.
const customer = (state, answers) =>
  service([account("cedarstore", { Role: "Account" })], { MailRecovery: true, ...state }, answers);
const ready = (more) =>
  job({
    Action: "prepareMail",
    State: "Completed",
    Path: "homedir/mail/cedarstore.example/info",
    Messages: 12,
    CanRestoreMail: true,
    Finished: hours(0),
    ...more,
  });

test("a page waits for a service that starts again", async () => {
  let down = false;
  const answer = service(undefined, { Jobs: [job()] });
  const p = await start("en", (r) => (down ? plain("The backup service is unavailable.", 503) : answer(r)));
  await p.run('load("cedarstore", "activity")');
  down = true;
  await p.wait();
  assert.match(text(p, "#notice"), /backup service is unavailable/);
  down = false;
  await p.wait();
  assert.equal(text(p, "#notice"), "");
});

both("a lost connection is said once, and the keyboard stays on its button", async (lang) => {
  let down = false;
  const answer = service(undefined, { Jobs: [job()] });
  const p = await start(lang, (request) => {
    if (down) throw new TypeError("Failed to fetch");
    return answer(request);
  });
  await p.run('load("cedarstore", "activity")');
  down = true;
  await p.wait();
  const again = p.button(await say(p, "refresh"), p.document.querySelector("#notice"));
  again.focus();
  await p.wait();
  assert.ok(p.document.activeElement === again);
});

both("a page that cannot load does not go on loading", async (lang) => {
  let down = true;
  const answer = service();
  const p = await start(lang, (r) => (down ? plain("The backup service is unavailable.", 503) : answer(r)));
  // The page starts with this panel. The small browser of these tests leaves it out.
  await p.run('($("view").append(div("panel first", t("loading_accounts"))), load().catch(report))');
  assert.ok(text(p, "#notice").includes(await p.run('said("The backup service is unavailable.")')));
  assert.equal(text(p), "");
  down = false;
  await press(p, "refresh", p.document.querySelector("#notice"));
  assert.equal(text(p, "#notice"), "");
  assert.ok(text(p).includes("cedarstore"));
});

test("a slow list of mailboxes is asked for once while a backup runs", async () => {
  let go;
  const mailboxes = () => new Promise((next) => (go = () => next({ Mailboxes: ["info@cedarstore.example"] })));
  const p = await start("en", customer({ Jobs: [job()] }, { mailboxes }));
  await p.run('answer({ part: "email", point: state.Points[0].ID })');
  for (let i = 0; i < 3; i++) await p.wait();
  assert.equal(p.requests.filter((r) => r.Action === "mailboxes").length, 1);
  go();
  await p.settle();
  assert.match(text(p, ".ask-list"), /info@cedarstore\.example/);
});

both("somebody who was signed out while choosing a mailbox can sign in again", async (lang) => {
  const p = await start(lang, customer({}, { mailboxes: () => login(200) }));
  await p.run('answer({ part: "email", point: state.Points[0].ID })');
  await press(p, "sign_in_again");
  assert.equal(p.page.reloaded, true);
});

test("a longer list of days stays long while a backup runs", async () => {
  const Points = Array.from({ length: 14 }, (_, i) => point((i + 1).toString(16), 5 + i * 24));
  const p = await start("en", customer({ Points, Jobs: [job()] }));
  await p.run('answer({ part: "email" })');
  assert.equal(p.document.querySelectorAll(".ask-line").length, 10);
  p.button("Show 4 older backups").click();
  await p.settle();
  assert.equal(p.document.querySelectorAll(".ask-line").length, 14);
  await p.wait();
  assert.equal(p.document.querySelectorAll(".ask-line").length, 14);
});

test("the keyboard goes on with the first of the older backups", async () => {
  const Points = Array.from({ length: 14 }, (_, i) => point((i + 1).toString(16), 5 + i * 24));
  const p = await start("en", service(undefined, { Points }));
  await p.run('load("cedarstore", "history")');
  p.button("Show 9 older backups").click();
  await p.settle();
  assert.ok(p.document.activeElement === p.document.querySelectorAll(".point")[5]);
  const c = await start("en", customer({ Points }));
  await c.run('answer({ part: "email" })');
  c.button("Show 4 older backups").click();
  await c.settle();
  assert.ok(c.document.activeElement === c.document.querySelectorAll(".ask-line")[10]);
});

both("messages that cannot come back are not announced as coming back", async (lang) => {
  const reason = "The storage is unavailable. Check it before retrying.";
  const p = await start(
    lang,
    customer(
      { Jobs: [ready()] },
      {
        mailReview: () => ({ Mail: { Folders: [], Targets: ["info@cedarstore.example"] } }),
        restoreMail: () => plain(reason, 503),
      },
    ),
  );
  await p.run(`(saveAsk({ account: "cedarstore", part: "email", job: "${id("1")}", goal: "merge" }), render())`);
  await p.settle();
  assert.ok(text(p, "#notice").includes(await p.run(`said("${reason}")`)));
  assert.equal(text(p, ".ask h2"), await say(p, "your_messages_are_ready"));
  assert.equal(p.document.querySelector(".band-pulse"), null);
});

test("the keyboard stays on a filter that was just used", async () => {
  const done = [job({ State: "Failed", Finished: hours(1) }), job({ ID: id("2"), State: "Completed", Finished: hours(2) })];
  const p = await start("en", service(undefined, { Jobs: done }));
  await p.run('load("cedarstore", "activity")');
  const chip = p.button("Problems 1");
  chip.focus();
  await chip.click();
  await p.settle();
  assert.equal(p.document.activeElement.textContent, "Problems 1");
});

test("the keyboard stays on the security button while an account works", async () => {
  const p = await start("en", service([account("cedarstore", { Active: true })]));
  await p.run('load("cedarstore", "accounts")');
  p.button("Security").focus();
  await p.wait();
  assert.equal(p.document.activeElement.textContent, "Security");
});

test("the keyboard stays on a finished job when the queue changes", async () => {
  let n = 0;
  const p = await start(
    "en",
    service(undefined, {}, {
      queue: () => ({ Queue: { Items: [{ Account: "labshop", Job: job({ ID: id(String(n)) }) }], Limits: { Workers: 1 } } }),
      recentJobs: () => ({
        RecentJobs: { Total: 1, Rows: [{ ...job({ ID: id("a"), State: "Completed", Finished: hours(1) }), Account: "olivepress" }] },
      }),
    }),
  );
  await p.run('load("cedarstore", "queue")');
  await p.settle();
  const line = () => p.document.querySelectorAll(".story-line").find((b) => b.textContent.startsWith("olivepress"));
  line().focus();
  n++;
  await p.wait();
  assert.ok(p.document.activeElement === line());
});

test("a window that opens late does not replace the next one", async () => {
  let go;
  const p = await start(
    "en",
    service(undefined, {}, {
      accountChoices: () => new Promise((next) => (go = () => next({ GroupProfiles: {}, Choices: { Accounts: [] } }))),
    }),
  );
  await p.run('load("cedarstore", "history")');
  p.run("chooseAccounts().catch(report)");
  await p.settle();
  p.document.querySelector("#dialog").close();
  await p.run("annotate(state.Points[0])");
  go();
  await p.settle();
  assert.equal(text(p, "#modalTitle"), await say(p, "recovery_point_details"));
});

test("a late answer closes only the window that asked", async () => {
  let go;
  const p = await start("en", service(undefined, {}, { backup: () => new Promise((next) => (go = () => next({ State: { Jobs: [] } }))) }));
  await p.run('load("cedarstore", "history")');
  await p.run('confirmTask("backup")');
  await press(p, "start_backup");
  p.document.querySelector("#dialog").close();
  await p.run("annotate(state.Points[0])");
  go();
  await p.settle();
  assert.equal(p.document.querySelector("#dialog").open, true);
  assert.equal(text(p, "#modalTitle"), await say(p, "recovery_point_details"));
});

both("a finished backup does not wait while a program runs after it", async (lang) => {
  const Hooks = [{ Name: "notify", When: "after", Status: "Running" }];
  const p = await start(lang, service(undefined, { Jobs: [job({ State: "Completed", Finished: hours(0), Hooks })] }));
  await p.run('load("cedarstore", "activity")');
  assert.equal(text(p, ".band h1"), await say(p, "done_backup"));
  assert.ok(text(p, ".band").includes(await say(p, "running_after_hooks")));
  await p.run('load("cedarstore", "history")');
  assert.ok(!text(p).includes(await say(p, "a_backup_is_waiting")));
});

both("a download that is over is not shown as ready", async (lang) => {
  const old = (age) => job({ Action: "downloadArchive", State: "Completed", CanFetch: true, Finished: hours(age) });
  const Jobs = [old(0.1)];
  const p = await start(lang, customer({ Jobs }));
  const open = () => p.run(`(saveAsk({ account: "cedarstore", part: "files", job: "${id("1")}" }), render())`);
  await open();
  assert.equal(text(p, ".ask h2"), await say(p, "your_download_is_ready"));
  await p.run(`(state.Jobs[0].Finished = "${hours(2)}", 0)`);
  await open();
  assert.equal(text(p, ".ask h2"), await say(p, "what_do_you_want_back"));
});

both("a download still starts when the clock of the computer is wrong", async (lang) => {
  const done = job({ Action: "downloadArchive", State: "Completed", CanFetch: true, Finished: hours(3) });
  const p = await start(lang, customer({ Jobs: [done] }, { form: () => ({}) }));
  await p.run(`(saveAsk({ account: "cedarstore", part: "files", job: "${id("1")}", goal: "fetch" }), render())`);
  assert.equal(p.requests.length > 0 && text(p, ".ask h2"), await say(p, "your_download_is_ready"));
});

test("somebody who comes back the next day does not read today at an old backup", async () => {
  const Points = [point("a", 1)];
  const p = await start("en", service([account("cedarstore")], { Points }));
  await p.run('load("cedarstore", "history")');
  const come = async () => {
    p.document.hidden = true;
    await p.fire("visibilitychange");
    p.document.hidden = false;
    p.requests.length = 0;
    await p.fire("visibilitychange");
    return p.requests.map((r) => r.Action);
  };
  assert.deepEqual(await come(), []);
  await p.run("(() => { const now = Date.now; Date.now = () => now() + 86400000; })()");
  assert.deepEqual(await come(), ["status", "list"]);
  await p.run('load("cedarstore", "policy")');
  await p.run("(() => { const now = Date.now; Date.now = () => now() + 86400000; })()");
  assert.deepEqual(await come(), []);
});

test("coming back does not take somebody out of a longer task", async () => {
  const p = await start("en", service([account("cedarstore", { HistoryCount: 1 })]));
  await p.run('load("cedarstore", "accounts")');
  await p.run("reassignHistories().catch(() => {})");
  const work = p.document.querySelector(".reassign");
  assert.ok(work);
  await p.run("(() => { const now = Date.now; Date.now = () => now() + 86400000; })()");
  await p.fire("visibilitychange");
  assert.ok(work.isConnected);
});

test("a file name with hidden characters looks the same in every window", async () => {
  const Path = "homedir/photo\u202egpj.exe",
    shown = /photo\ufffdgpj\.exe/;
  const undo = job({ Action: "applyFiles", State: "Completed", Path, CanUndo: true, Finished: hours(1) });
  const p = await start(
    "en",
    service(undefined, { Jobs: [undo] }, {
      browse: () => ({ Entries: [] }),
      fileReview: () => ({ Review: { Totals: { Create: 1, Replace: 0, Folders: 0, Same: 0, Skipped: 0 } } }),
    }),
  );
  await p.run('load("cedarstore", "activity")');
  assert.match(text(p), shown);
  for (const open of [
    "confirmUndo(state.Jobs[0])",
    "fileReview(state.Jobs[0])",
    'confirmTask("copy", { Path: state.Jobs[0].Path }, state.Points[0])',
    "browse(state.Points[0], state.Jobs[0].Path)",
  ]) {
    await p.run(open);
    assert.match(text(p, "#body"), shown);
  }
});

test("the settings of an account that is gone are not saved for another one", async () => {
  const both = [account("cedarstore"), account("labshop")];
  let go, slow;
  const answer = service(both, {}, { policy: () => ({}) });
  const p = await start("en", async (request) => {
    if (slow && request.Action === "list") await new Promise((next) => (go = next));
    return answer(request);
  });
  await p.run('load("cedarstore", "history")');
  slow = true;
  p.run("load().catch(report)");
  await p.settle();
  await press(p, "settings", p.document.querySelector("#nav"));
  const form = p.document.querySelector(".settings-form");
  form.querySelectorAll("input").find((n) => n.type === "email").value = "cedar@example.test";
  form.oninput({ target: form });
  both.shift();
  slow = false;
  go();
  await p.settle();
  assert.match(text(p), /How labshop is backed up/);
  assert.equal(p.document.querySelector(".settings-form").querySelectorAll("input").find((n) => n.type === "email").value, "");
});

test("a busy queue does not turn the pages of the finished jobs back", async () => {
  let n = 0;
  const p = await start(
    "en",
    service(undefined, {}, {
      queue: () => ({ Queue: { Items: [{ Account: "labshop", Job: job({ ID: id(String(n)) }) }], Limits: { Workers: 1 } } }),
      recentJobs: ({ Cursor }) => ({
        RecentJobs: { Total: 90, Next: Cursor ? 0 : 50, Rows: [{ ...job({ State: "Completed", Finished: hours(1) }), Account: "shop" + Cursor }] },
      }),
    }),
  );
  await p.run('load("cedarstore", "queue")');
  await p.settle();
  await press(p, "older");
  assert.match(text(p), /shop50/);
  n++;
  await p.wait();
  assert.match(text(p), /shop50/);
});

// The windows for administrators.
const quoted = (value) => JSON.stringify(value);
const fullPlan = (more) => ({
  ID: id("4"),
  Name: "Weekly files",
  Scope: { Parts: ["account"] },
  Retention: { Last: 0, Daily: 0, Weekly: 0, Monthly: 0 },
  ...more,
});

both("a setting that cannot be saved is shown, also in a closed part of the page", async (lang) => {
  const p = await start(lang, service(undefined, {}, { policy: () => ({}) }));
  await p.run('load("cedarstore", "policy")');
  const view = p.document.querySelector("#view");
  const save = () => press(p, "save", view.querySelector(".settings-save"));
  const hidden = (node) => {
    for (let n = node; n; n = n.parentElement) if (n.tagName === "DETAILS" && !n.open) return true;
    return false;
  };
  const refuses = async (field) => {
    assert.equal(hidden(field), true);
    field.checkValidity = field.reportValidity = () => false;
    await save();
    field.checkValidity = field.reportValidity = () => true;
    assert.equal(hidden(field), false);
    for (const part of view.querySelectorAll("details")) part.open = false;
  };
  const days = view.querySelector(".plan-lock input");
  await refuses(days);
  await refuses(view.querySelector(".monitor-duration input"));
  days.value = "30";
  days.oninput();
  await save();
  assert.equal(hidden(view.querySelector(".lock-consent input")), false);
  assert.ok(!p.requests.some((r) => r.Action === "policy"));
});

both("a time zone that the service does not know is refused beside its field", async (lang) => {
  const p = await start(lang, service(undefined, {}, { savePlan: () => ({}) }));
  await p.run('load("cedarstore", "plans")');
  await p.run(`editPlan(${quoted(fullPlan())})`);
  await press(p, "add_schedule");
  const zone = p.document.querySelector(".schedule-extra input");
  let reason = "";
  zone.setCustomValidity = (text) => (reason = text);
  zone.value = "+03:00";
  await press(p, "save_job");
  assert.equal(reason, await say(p, "enter_a_time_zone_such_as"));
  assert.ok(!p.requests.some((r) => r.Action === "savePlan"));
  zone.value = "Europe/Athens";
  await press(p, "save_job");
  assert.equal(p.requests.find((r) => r.Action === "savePlan").Plan.Times[0].Calendar.Zone, "Europe/Athens");
});

both("a copy of a job or filter gets a name that fits", async (lang) => {
  const Name = "n".repeat(80);
  const p = await start(lang, service(undefined, {}, { accountFilters: () => ({ Filters: [{ ID: id("9"), Version: id("8"), Name, Filter: { Status: "any", All: true } }] }) }));
  await p.run('load("cedarstore", "plans")');
  await p.run(`duplicatePlan(${quoted(fullPlan({ Name }))})`);
  const length = () => p.document.querySelector("#view").querySelectorAll("input").find((n) => n.maxLength === 80).value.length;
  assert.equal(length(), 80);
  await p.run("filterLibrary()");
  await p.document.querySelector(`#view [aria-label="${(await say(p, "duplicate")) + " · " + Name}"]`).click();
  assert.equal(length(), 80);
});

both("a shared job with the name of another one says so", async (lang) => {
  const Filter = { Status: "any", All: true };
  const taken = { Version: id("a"), Plan: fullPlan({ ID: id("1"), Name: "Every night" }), Filter };
  const p = await start(lang, service(undefined, {}, { groupJobs: () => ({ Groups: [taken] }), groupProfiles: () => ({ GroupProfiles: {} }), saveGroup: () => ({}) }));
  await p.run('load("cedarstore", "plans")');
  await p.run(`editPlan({ ...${quoted(taken.Plan)}, ID: "", Name: "every NIGHT" }, { Filter: ${quoted(Filter)} }, [], [${quoted(taken)}])`);
  await press(p, "save_job");
  assert.ok(text(p, "#notice").startsWith(await say(p, "use_a_unique_job_name")));
  assert.ok(!p.requests.some((r) => r.Action === "saveGroup"));
  await p.run(`editPlan(${quoted(taken.Plan)}, ${quoted(taken)}, [], [${quoted(taken)}])`);
  await press(p, "save_job");
  assert.ok(p.requests.some((r) => r.Action === "saveGroup"));
});

const inDays = (n) => hours(-24 * n);
const gone = (more) => ({ Name: "flowershop", Domain: "flowershop.example", ID: id("c"), Since: inDays(-88), Count: 14, Bytes: 1e9, ...more });

both("the review of deleted accounts names the day on which the service deletes", async (lang) => {
  // The email went out five days ago, so only two days are left.
  const Due = inDays(2);
  const Deleted = { Mode: "expire", Days: 90, Email: "admin@example.test", Revision: "r", Accounts: [gone({ Warned: inDays(-5), Due })] };
  const p = await start(lang, service(undefined, {}, { deletedAccounts: () => ({ Deleted }) }));
  await p.run('load("cedarstore", "accounts")');
  await p.run("deletedAccounts()");
  const body = p.document.querySelector("#body");
  for (let i = 0; i < 3; i++) await press(p, "continue", body);
  const day = (time) => p.run(`dateOf(${quoted(time)})`);
  assert.ok(text(p, "#body").includes(await p.run(`t("first_to_go", { name: "flowershop", date: ${quoted(await day(Due))} })`)));
  // Another rule starts with a new email and a full week.
  await press(p, "back", body);
  await press(p, "back", body);
  await body.querySelectorAll("input")[0].click();
  await press(p, "continue", body);
  await press(p, "continue", body);
  assert.ok(text(p, "#body").includes(await day(inDays(7))));
});

both("the accounts page shows a new rule for deleted accounts, however its window closes", async (lang) => {
  const view = (Mode) => ({ Mode, Revision: "r", Suggested: "admin@example.test", Accounts: [] });
  const p = await start(
    lang,
    service(undefined, {}, { list: () => ({ Accounts: [account("cedarstore")], Deleted: view("") }), deletedAccounts: () => ({ Deleted: view("") }), saveDeletedRule: () => ({ Deleted: view("ask") }) }),
  );
  await p.run('load("cedarstore", "accounts")');
  assert.ok(text(p).includes(await say(p, "their_backups_stay_forever")));
  await p.run("deletedAccounts()");
  const body = p.document.querySelector("#body");
  await body.querySelectorAll("input")[1].click();
  await press(p, "continue", body);
  await press(p, "save", body);
  p.document.querySelector("#dialog").close();
  assert.ok(text(p).includes(await say(p, "you_get_an_email_and_decide")));
});

both("nothing was deleted is only said when the service refused", async (lang) => {
  let answer;
  const p = await start(lang, service(undefined, {}, { removeDeleted: () => answer() }));
  await p.run('load("cedarstore", "accounts")');
  const title = async (reply) => {
    answer = reply;
    await p.run(`removeDeletedAccount(${quoted(gone())})`);
    const body = p.document.querySelector("#body");
    await body.querySelector("input").click();
    await press(p, "delete_for_good", body);
    return text(p, "#modalTitle");
  };
  const nothing = await say(p, "nothing_was_deleted");
  assert.equal(await title(() => plain("access denied", 403)), nothing);
  assert.notEqual(await title(() => plain("Operation unavailable", 503)), nothing);
  assert.notEqual(await title(() => { throw new TypeError("Failed to fetch"); }), nothing);
});

// Close the window while the service works, open another one and type there.
const late = {
  "the rule for deleted accounts": { action: "deletedAccounts", open: "deletedAccounts()" },
  "a new save location": { action: "storage", open: "addLocation()" },
  "a deleted account": { action: "removeDeleted", open: `removeDeletedAccount(${quoted(gone())})`, sure: true, key: "delete_for_good" },
  "a deleted account that is refused": { action: "removeDeleted", open: `removeDeletedAccount(${quoted(gone())})`, sure: true, key: "delete_for_good", reply: () => plain("access denied", 403) },
  "an encryption change": { action: "encryptStorage", open: 'editEncryption({ Account: "cedarstore", Label: "", Open: true })', key: "encrypt" },
  "an activation": { action: "activateRecovery", open: 'confirmRecovery({ Name: "labshop" })', name: "labshop", key: "activate" },
  "a selected history": { action: "selectHistory", open: `selectHistory({ Name: "labshop" }, { ID: "${id("b")}", Select: "s", UID: 1, Created: "1" })`, sure: true, name: "labshop", key: "select_and_hold" },
  "a separate history": { action: "separateHistory", open: `separateHistory({ Name: "labshop", Live: { Name: "labshop", Created: "1" }, Destinations: [{ Name: "local", Approval: "a" }], Entries: [{ ID: "${id("b")}", UID: 1, Created: "1" }] })`, sure: true, name: "labshop", key: "start_separate_history" },
};
late["a changed rule"] = { action: "saveDeletedRule", open: "deletedAccounts()", steps: ["continue"], key: "save" };
for (const [what, { action, open: window, sure, name, steps = [], key, reply }] of Object.entries(late))
  test("a late answer leaves the next window alone: " + what, async () => {
    let answer;
    const p = await start("en", service(undefined, {}, { deletedAccounts: () => ({ Deleted: { Mode: "", Accounts: [] } }), [action]: () => new Promise((done) => (answer = done)) }));
    await p.run('load("cedarstore", "accounts")');
    p.run(window);
    await p.settle();
    const body = p.document.querySelector("#body");
    if (sure) await body.querySelector("[type=checkbox]").click();
    if (name) {
      const field = body.querySelectorAll("input").at(-1);
      field.value = name;
      field.oninput();
    }
    for (const step of steps) await press(p, step, body);
    if (key) {
      p.button(await say(p, key), body).click();
      await p.settle();
    }
    assert.ok(answer, "the service was not asked");
    p.document.querySelector("#dialog").close();
    await p.run("editTags()");
    body.querySelector("input").value = "typed";
    answer(reply ? reply() : { Deleted: { Mode: "", Accounts: [] }, Storage: { Profiles: [], Repositories: [] } });
    await p.settle();
    assert.equal(p.document.querySelector("#dialog").open, true);
    assert.equal(text(p, "#modalTitle"), await p.run('t("account_tags_for", { target: "cedarstore" })'));
    assert.equal(body.querySelector("input").value, "typed");
    assert.equal(await p.run("active.Name"), "cedarstore");
  });

const foundIn = (names) => quoted(names.map((Name) => ({ Name, Folder: "thebackup-" + Name })));
const picking = (p, names) => p.run(`pickAccounts({ element: div(""), phase() {} }, "box", ${foundIn(names)}, () => {})`);

test("only the accounts that the question names come back", async () => {
  let second;
  const p = await start(
    "en",
    service(undefined, {}, {
      readFound: (r) => {
        const answer = { Found: [{ Name: nameOf(r), Points: [point("a", 5)] }] };
        return r.Path.endsWith("labshop") ? new Promise((done) => (second = () => done(answer))) : answer;
      },
      restoreConditions: () => ({ Conditions: { Items: [] } }),
      bringBack: () => ({}),
    }),
  );
  await picking(p, ["cedarstore", "labshop"]);
  const body = p.document.querySelector("#body");
  await press(p, "continue", body);
  assert.equal(text(p, "#modalTitle"), await p.run('t("bring_one_back", { name: "cedarstore" })'));
  second();
  await p.settle();
  await press(p, "bring_accounts_back", body);
  assert.deepEqual(p.requests.filter((r) => r.Action === "bringBack").map((r) => r.Account), ["cedarstore"]);
});

test("choosing an account to bring back keeps the keyboard on it", async () => {
  const p = await start("en", service(undefined, {}, { readFound: (r) => ({ Found: [{ Name: nameOf(r), ...(r.Path.endsWith("labshop") ? { Encrypted: true } : { Points: [point("a", 5)] }) }] }) }));
  await picking(p, ["cedarstore", "labshop"]);
  const body = p.document.querySelector("#body");
  const box = body.querySelector("input:not(:disabled)");
  box.focus();
  await box.click();
  assert.equal(p.document.activeElement.getAttribute("aria-label"), "cedarstore");
  assert.equal(p.document.activeElement.checked, false);
  const key = p.button(await say(p, "i_have_the_key"), body);
  key.focus();
  await key.click();
  assert.equal(p.document.activeElement.type, "password");
});

test("the steps of a reassignment keep the keyboard and announce themselves", async () => {
  const entry = { ID: id("b"), UID: 1, Created: "1", Count: 1, Matches: true, Select: "s" };
  const View = { Live: { UID: 1, Created: "1" }, Owner: "root", Entries: [entry] };
  const p = await start(
    "en",
    service([account("cedarstore", { HistoryCount: 1 }), account("labshop")], {}, {
      historyCandidates: () => ({ HistoryRows: [{ Account: "cedarstore", View }] }),
      historyDates: () => ({ HistoryRows: [{ Account: "cedarstore", View }] }),
      holdHistories: () => ({ HistoryRows: [{ Account: "cedarstore", Issue: "The account or history changed. Review it again." }] }),
    }),
  );
  // A browser takes the focus away from an inert part of the page and gives none to it.
  const kind = Object.getPrototypeOf(p.document.body),
    focus = kind.focus;
  Object.defineProperty(kind, "inert", {
    configurable: true,
    get() {
      return !!this.dataset.inert;
    },
    set(on) {
      this.dataset.inert = on ? "yes" : "";
      if (on && this.contains(p.document.activeElement)) p.document.focused = null;
    },
  });
  kind.focus = function () {
    for (let n = this; n; n = n.parentElement) if (n.inert) return;
    focus.call(this);
  };
  try {
    await p.run('load("cedarstore", "accounts")');
    await p.run("reassignHistories()");
    const dates = p.button(await say(p, "check_backup_dates"));
    dates.focus();
    await press(p, "check_backup_dates");
    assert.equal(p.document.activeElement, dates);
    await press(p, "select_identity_matches");
    await p.document.querySelector("#view .reassign-actions .primary").click();
    const body = p.document.querySelector("#body"),
      field = body.querySelector("input");
    field.value = "HOLD 1";
    field.oninput();
    await press(p, "place_on_hold_2", body);
    assert.equal(p.document.activeElement.tagName, "H1");
    assert.equal(p.document.activeElement.textContent, await say(p, "review_access"));
  } finally {
    kind.focus = focus;
    delete kind.inert;
  }
});

both("the monitor names the default backup in the language of the page", async (lang) => {
  const row = { Account: "cedarstore", PlanID: "", Name: "Default backup", Monitor: { GapMinutes: 60 }, Status: "Idle" };
  const p = await start(
    lang,
    service(undefined, {}, {
      queue: () => ({ Queue: { Items: [], Limits: { Workers: 2 }, Warnings: [], Critical: 0 } }),
      recentJobs: () => ({ RecentJobs: { Hours: 72, Total: 0, Rows: [] } }),
      monitoring: () => ({ Monitoring: { Rows: [row], Recent: [{ ...row, Reason: "missing", Minutes: 60, Since: hours(2), Closed: hours(1) }], Checked: hours(0), Delivery: { Frequency: "" }, Last: { Status: "" } } }),
    }),
  );
  await p.run('load("cedarstore", "queue")');
  await p.run("monitorScreen()");
  const name = () => p.document.querySelector("#view .monitor-row strong").textContent;
  assert.equal(name(), await say(p, "default_backup"));
  const view = p.document.querySelector("#view .monitor-filters select");
  view.value = "cleared";
  view.onchange();
  assert.equal(name(), await say(p, "default_backup"));
});

both("a full or read-only storage place does not look ready", async (lang) => {
  const place = (Limits) => ({ Storage: { Profiles: [], Repositories: [{ Account: "cedarstore", Label: "", Type: "local", Destination: "local", Pinned: true, Limits, Address: "/backup", Usage: { Total: 1e12, Available: 0 } }] } });
  let limits = {};
  const p = await start(lang, service(undefined, {}, { storage: () => place(limits) }));
  await p.run('load("cedarstore", "storage")');
  const sheet = () => p.document.querySelector("#view .place-sheet");
  assert.ok(sheet().querySelector(".facts").textContent.includes((await p.run("bytes(0)")) + (await say(p, "fact_free"))));
  assert.equal(sheet().querySelector(".tag").textContent, await say(p, "place_works"));
  limits = { ReadOnly: true };
  await p.run("load()");
  assert.equal(sheet().querySelector(".tag").textContent, await say(p, "read_only"));
});

test("new keys for S3 show the region that they are tried with", async () => {
  const p = await start("en", service(undefined, {}, { saveLocation: () => ({}) }));
  await p.run('load("cedarstore", "storage")');
  for (const region of ["eu-central-1", "us-east-1"]) {
    const Region = region === "us-east-1" ? "" : region;
    await p.run(`addLocation({ current: { Name: "bucket", Type: "s3", Region: "${Region}", Address: "s3:https://s3.example.test/shop" } })`);
    const field = p.document.querySelector("#body").querySelectorAll("label").find((n) => n.textContent === "Region").querySelector("input");
    assert.equal(field.value, region);
    assert.equal(field.closest("details"), null);
  }
});

both("the recovery review says why an account could not be created", async (lang) => {
  const Problem = "The package needs a home directory and matching cPanel account configuration.";
  const info = { Name: "cedarstore", Missing: true, Plans: 0, Schedules: 0, Protected: 0, PreviousUID: 1, PreviousHome: "/home/cedarstore", PreviousCreated: "1", LastCreation: job({ Action: "restoreMissing", State: "Failed", Point: id("a"), Problem }) };
  const p = await start(lang, service([account("cedarstore", { Held: true, Missing: true })], {}, { status: () => ({ Recovery: info }) }));
  await p.run('load("cedarstore", "history")');
  assert.ok(text(p).includes(await p.run(`said(${quoted(Problem)})`)));
});

test("the confirmation of a recovery has one row of buttons", async () => {
  const p = await start("en", service());
  await p.run('load("cedarstore", "accounts")');
  await p.run('confirmRecovery({ Name: "cedarstore" })');
  const keys = p.document.querySelector("#body").querySelectorAll("button").map((b) => b.textContent);
  assert.deepEqual(keys, [await say(p, "cancel"), await say(p, "activate")]);
});

both("this server has the same name in every list of storage places", async (lang) => {
  const Filter = { Status: "active", All: true };
  const shared = { Version: id("a"), Plan: fullPlan({ ID: id("1") }), Filter, Enrol: "local", Profile: "p" };
  const p = await start(lang, service(undefined, {}, { groupJobs: () => ({ Groups: [shared] }), groupProfiles: () => ({ GroupProfiles: { local: "p" } }) }));
  await p.run('load("cedarstore", "plans")');
  const here = await say(p, "this_server");
  await p.run(`editPlan(${quoted(shared.Plan)}, ${quoted(shared)})`);
  assert.ok(p.document.querySelector("#view .group-enrol select").options.some((o) => o.textContent.endsWith(" · " + here)));
  await p.run(`separateHistory({ Name: "labshop", Live: { Name: "labshop", Created: "1" }, Destinations: [{ Name: "local", Approval: "a" }], Entries: [{ ID: "${id("b")}", UID: 1, Created: "1" }] })`);
  const place = p.document.querySelector("#body select").options[0];
  assert.deepEqual([place.textContent, place.text], [here, "local"]);
  await p.run('recoveryReview({ Name: "cedarstore", Missing: false, Ready: false, Directory: true })');
  assert.ok(text(p).includes("cedarstore · " + here));
});

// The restore windows and the two-step verification.
const factor = (more) => ({
  Actor: "root",
  Admin: true,
  Enrolled: true,
  Verified: true,
  Mode: "optional",
  Minutes: 15,
  RequireCLI: true,
  Approval: id("a"),
  Expires: hours(-0.25),
  ...more,
});
const challenge = () => Response.json({ Security: factor({ Verified: false }) }, { status: 428 });
const field = (page) => page.document.querySelector(".factor-entry input");
const heading = (page) => text(page, "#view h1");
// Let only the time pass that the test names, in minutes.
const pass = async (page, minutes) => {
  for (const [key, { run, wait }] of [...page.timers])
    if (wait <= minutes * 60000) {
      page.timers.delete(key);
      run();
    }
  await page.settle();
};
// An answer that waits until the test lets it go.
const held = (reply) => {
  let go;
  const wait = new Promise((next) => (go = next));
  return Object.assign(async () => (await wait, reply()), { go });
};

both("a computer with a wrong clock can still sign in", async (lang) => {
  let signedIn = false;
  const accounts = [account("cedarstore")];
  const answers = {
    list: () => (signedIn ? { Accounts: accounts, SecurityEnabled: true } : challenge()),
    // An hour behind the clock of this computer.
    mfaUnlock: () => ((signedIn = true), { Security: factor({ Session: id("7"), Expires: hours(0.75) }) }),
    mfaLock: () => ((signedIn = false), { Security: factor({ Verified: false }) }),
  };
  const p = await start(lang, service(accounts, {}, answers));
  assert.equal(heading(p), await say(p, "verify_your_identity"));
  field(p).value = "123456";
  await press(p, "verify");
  await pass(p, 14);
  assert.equal(signedIn, true);
  assert.equal(await p.run("active.Name"), "cedarstore");
  await pass(p, 15);
  assert.equal(signedIn, false);
  assert.equal(heading(p), await say(p, "verify_your_identity"));
});

const setupAnswers = {
  mfaBegin: () => ({
    Security: factor({ Enrolled: false, Ticket: id("8"), SetupKey: "KEY", QR: "", Deadline: hours(1) }),
  }),
};
both("a setup lasts its ten minutes on a computer with a wrong clock", async (lang) => {
  const p = await start(lang, service(undefined, {}, setupAnswers));
  await p.run('beginFactor("")');
  await pass(p, 9);
  assert.equal(heading(p), await say(p, "connect_an_authenticator"));
  assert.match(text(p, ".factor-secret"), /KEY/);
  await pass(p, 10);
  assert.equal(p.document.querySelector(".factor-secret"), null);
});


both("a setup that ran out says so", async (lang) => {
  const p = await start(lang, service(undefined, {}, setupAnswers));
  await p.run('beginFactor("")');
  await pass(p, 10);
  assert.ok(text(p, "#notice").startsWith(await say(p, "setup_expired_refresh_and_start_again")));
});

test("a setup code for a customer can be read on a computer with a wrong clock", async () => {
  const Targets = [{ Name: "cedarstore", Approval: id("a") }];
  const answers = {
    mfaManage: () => ({ Security: factor({ Targets }) }),
    mfaInvite: () => ({ Security: factor({ Invitation: "SETUPCODE", Deadline: hours(1) }) }),
  };
  const p = await start("en", service(undefined, {}, answers));
  await p.run("manageFactors()");
  await press(p, "manage", p.document.querySelector("#body"));
  await press(p, "issue_setup_code");
  await pass(p, 9);
  assert.equal(text(p, "#body .factor-secret"), "SETUPCODE");
  await pass(p, 10);
  assert.equal(text(p, "#body .factor-secret"), "Expired");
});

test("a code works the way the authenticator shows it", async () => {
  const sent = [];
  const answers = { list: challenge, mfaUnlock: (r) => (sent.push(r.Auth.Code), plain("not accepted", 401)) };
  const p = await start("en", service(undefined, {}, answers));
  assert.ok(field(p).maxLength >= "123 456".length);
  field(p).value = "123 456";
  await press(p, "verify");
  assert.deepEqual(sent, ["123456"]);
  assert.match(text(p, ".factor-entry"), /not accepted/);
});

test("a second question for the code keeps what somebody typed", async () => {
  const late = held(challenge);
  const session = { getItem: () => JSON.stringify({ tab: "history", account: "cedarstore" }), setItem() {} };
  const p = await start("en", service(undefined, {}, { list: challenge, status: late }), { session });
  assert.equal(heading(p), "Verify your identity");
  field(p).value = "1234";
  late.go();
  await p.settle();
  assert.equal(field(p).value, "1234");
});

both("verifying while the protection is off says how to go on", async (lang) => {
  const answers = {
    mfaStatus: () => ({ Security: factor({ Mode: "off", Verified: false }) }),
    mfaUnlock: () => ({ Security: factor({ Mode: "off", Session: id("7") }) }),
  };
  const p = await start(lang, service(undefined, {}, answers));
  await p.run("showSecurity()");
  field(p).value = "123456";
  await press(p, "verify");
  assert.ok(text(p, "#notice").startsWith(await say(p, "verified_open_security_again_to_continue")));
});

// Each of these windows needs an answer first. Somebody may be elsewhere by then.
for (const [open, action, reply] of [
  ["showSecurity()", "mfaStatus", () => ({ Security: factor() })],
  ["manageFactors()", "mfaManage", () => ({ Security: factor({ Targets: [] }) })],
  ["viewNotices()", "privacy", () => ({ Privacy: { Policy: "Text", AcceptedAt: hours(1) } })],
])
  test("a late answer to " + action + " leaves the window alone that is open by then", async () => {
    const late = held(reply);
    const p = await start("en", service(undefined, {}, { [action]: late }));
    await p.run('load("cedarstore", "history")');
    p.run(open);
    await p.settle();
    const loading = p.document.querySelector("#body .skeleton");
    p.document.querySelector("#dialog").close();
    await p.run("annotate(state.Points[0])");
    p.document.querySelector("#body input").value = "before the move";
    late.go();
    await p.settle();
    assert.equal(p.document.querySelector("#body input")?.value, "before the move");
    assert.ok(loading, "nothing said that the window is on its way");
  });

for (const [name, open, steps, action] of [
  ["the notices", "manageNotices()", ["review_changes", "turn_off_notices"], "savePrivacy"],
  ["the reseller defaults", 'resellerSettings("")', ["review_permissions", "apply_defaults"], "saveResellerDefaults"],
  ["the verification", "showSecurity()", ["server_settings", "apply_settings"], "mfaPolicy"],
])
  test("saving " + name + " does not close the window that is open by then", async () => {
    const late = held(() => ({ Security: factor({ Session: id("7") }) }));
    const answers = {
      privacy: () => ({ Privacy: { Revision: "r", Agreement: "", Policy: "Text" } }),
      resellerDefaults: () => ({ Reseller: { Revision: "r" } }),
      mfaStatus: () => ({ Security: factor() }),
      [action]: late,
    };
    const p = await start("en", service(undefined, {}, answers));
    await p.run('load("cedarstore", "history")');
    await p.run(open);
    const texts = p.document.querySelectorAll("#body textarea");
    if (texts.length) ((texts[1].value = ""), texts[1].oninput());
    for (const step of steps) await press(p, step, p.document.querySelector("#body"));
    p.document.querySelector("#dialog").close();
    await p.run("annotate(state.Points[0])");
    late.go();
    await p.settle();
    assert.ok(p.requests.some((r) => r.Action === action));
    assert.equal(p.document.querySelector("#dialog").open, true);
  });

test("a mailbox search that works again takes the old error away", async () => {
  const saved = (i) => ({ Saved: { Address: "user" + i + "@cedarstore.example", QuotaMB: 1 }, Revision: id("9") });
  let busy = false;
  const answers = {
    mailboxReview: () =>
      busy
        ? plain("another operation is already running for this account", 409)
        : { Mailbox: { Total: 120, Accounts: Array.from({ length: 50 }, (_, i) => saved(i)) } },
  };
  const p = await start("en", service(undefined, {}, answers));
  await p.run('load("cedarstore", "history")');
  await p.run("mailboxSettings(state.Points[0])");
  const find = async (word) => {
    const query = p.document.querySelector("#body .mailbox-search input");
    query.value = word;
    query.oninput();
    await pass(p, 1);
  };
  const problems = () => p.document.querySelectorAll("#body .window-problem").length;
  busy = true;
  await find("u");
  await find("us");
  assert.equal(problems(), 1);
  busy = false;
  await find("user");
  assert.equal(problems(), 0);
  assert.match(text(p, "#body .mailbox-search"), /1–50 of 120/);
});

both("a certificate is read out with the date that it is chosen by", async (lang) => {
  const cert = (c, NotAfter) => ({ Issuer: "R11", Fingerprint: id(c), NotBefore: hours(9), NotAfter, Names: [], Issue: "" });
  const [later, over] = [hours(-900), hours(1)];
  const SSL = { Target: "cedarstore.example", Names: [], Options: [cert("b", later), cert("c", over)] };
  const p = await start(lang, service(undefined, {}, { sslSites: () => ({ SSLSites: [SSL.Target] }), sslReview: () => ({ SSL }) }));
  await p.run('load("cedarstore", "history")');
  await p.run("sslReview(state.Points[0])");
  const said = p.document.querySelectorAll(".ssl-list input").map((n) => n.ariaLabel);
  assert.ok(said[0].includes(await p.run(`t("expires", { date: when("${later}") })`)));
  assert.ok(said[1].includes(await p.run(`t("expired_2", { date: when("${over}") })`)));
});

both("a refused feature does not close the page of a reseller, a refused account does", async (lang) => {
  let open = true;
  const answers = { dnsReview: () => plain("access denied", 403) };
  const answer = service([account("cedarstore", { Role: "Reseller" })], {}, answers);
  const p = await start(lang, (r) => (r.Action === "status" && !open ? plain("access denied", 403) : answer(r)));
  await p.run('load("cedarstore", "history")');
  const refused = () => p.run('api("dnsReview").catch(report)').then(() => p.settle());
  await refused();
  assert.ok(text(p, "#notice").includes(await p.run('said("access denied")')));
  assert.equal(await p.run("active?.Name"), "cedarstore");
  assert.ok(text(p).includes("cedarstore"));
  open = false;
  await refused();
  assert.ok(text(p, "#notice").includes(await say(p, "account_access_is_no_longer_available")));
  assert.equal(await p.run("active"), undefined);
  assert.equal(text(p), "");
});

both("the form of a job is not dropped without a word", async (lang) => {
  const p = await start(lang, service(undefined, {}, { groupJobs: () => ({ Groups: [], Filters: [] }) }));
  await p.run('load("cedarstore", "plans")');
  await p.run("editPlan()");
  assert.equal(await p.run("unsaved()"), false);
  p.document.querySelector("#view input").value = "Every night";
  assert.equal(await p.run("unsaved()"), true);
  await p.run('report(new Error("busy"))');
  await press(p, "refresh", p.document.querySelector("#notice"));
  assert.ok(text(p, "#dialog").includes(await say(p, "you_have_unsaved_changes")));
  await press(p, "stay_here", p.document.querySelector("#dialog"));
  assert.equal(p.document.querySelector("#view input").value, "Every night");
  await p.run('leave(() => load("cedarstore", "history"))');
  await press(p, "leave_without_saving", p.document.querySelector("#dialog"));
  assert.equal(await p.run("tab"), "history");
});

test("a window says only its last problem", async () => {
  const p = await start("en", service());
  await p.run('load("cedarstore", "history")');
  await p.run('modal("copy", "A window", el("p", "", "text"))');
  await p.run('(report(new Error("first")), report(new Error("second")))');
  const problems = p.document.querySelectorAll("#dialog .window-problem");
  assert.deepEqual(problems.map((n) => n.textContent), ["second"]);
});

both("somebody who only wanted the security settings can go back to the backups", async (lang) => {
  const Security = { Actor: "root", Admin: true, Enrolled: true, Verified: false, Mode: "off" };
  const p = await start(lang, service(undefined, {}, { mfaStatus: () => ({ Security }) }));
  await p.run('load("cedarstore", "history")');
  await p.run("showSecurity()");
  await press(p, "continue_to_backups");
  assert.ok(text(p).includes("cedarstore"));
});

both("a website that is still closed after a restore is not called an unsupported file", async (lang) => {
  const Problem =
    "The files are back, but the web server cannot read their folder yet, so the website may show an error. The administrator has to give the folder to the web server again.";
  const closed = job({ Action: "applyFiles", State: "Partial", Finished: hours(0), Problem });
  const p = await start(lang, service(undefined, { Jobs: [closed] }));
  await p.run('load("cedarstore", "activity")');
  assert.ok(p.document.querySelector(".story-line .badge.fail"));
  await p.document.querySelector(".story-line").click();
  const shown = text(p);
  assert.ok(shown.includes(lang === "en" ? Problem : "ο web server δεν μπορεί ακόμη"), shown);
  assert.ok(!shown.includes(await say(p, "unsupported_items_skipped")));
});

both("a backup with an incomplete database says which one, and does not look failed or safe", async (lang) => {
  const Problem =
    "A damaged table or a broken view kept cPanel from saving everything. Repair or remove it in phpMyAdmin, then make a new backup.";
  const gap = job({ State: "Partial", Stage: "retention", Finished: hours(0), Problem, Warning: Problem, Databases: ["cedar_shop"] });
  const p = await start(lang, service(undefined, { Jobs: [gap] }));
  await p.run('load("cedarstore", "history")');
  const title = await say(p, "story_database_gap");
  assert.ok(text(p).includes(title) && text(p).includes("cedar_shop"));
  assert.ok(!text(p).includes(await say(p, "the_last_backup_failed")));
  await p.run('load("cedarstore", "activity")');
  assert.ok(p.document.querySelector(".story-line .badge.fail"));
  assert.ok(text(p, ".story-line").includes(title));
  await p.document.querySelector(".story-line").click();
  assert.ok(text(p).includes("cedar_shop"));
  await p.run('(delete state.Jobs[0].Databases, (tab = "history"), render())');
  assert.ok(text(p).includes(await say(p, "story_databases_unknown")));
  await p.run('((state.Jobs[0].Databases = ["cedar_shop"]), (tab = "activity"), render())');
  assert.ok(text(p).includes(lang === "en" ? Problem : "εμπόδισε το cPanel να τα αποθηκεύσει όλα"));
});

test("an account that cPanel renamed comes back under its present name", async () => {
  const sent = [];
  const p = await start("en", service(undefined, {}, {
    readFound: (r) => ({ Found: [{ Name: nameOf(r) === "labshop" ? "cedarstore" : "cedarwood", Points: [point("a", 5)] }] }),
    restoreConditions: () => ({ Conditions: { Items: [] } }),
    bringBack: (r) => (sent.push([r.Account, r.Path]), {}),
  }));
  await picking(p, ["cedarstore", "labshop"]);
  const boxes = p.document.querySelectorAll("#body input");
  assert.deepEqual(boxes.map((b) => [b.getAttribute("aria-label"), b.checked]), [["cedarwood", true], ["cedarstore", true]]);
  await press(p, "continue", p.document.querySelector("#body"));
  await press(p, "bring_accounts_back", p.document.querySelector("#body"));
  assert.deepEqual(sent.map((s) => s[0]), ["cedarwood", "cedarstore"]);
});
