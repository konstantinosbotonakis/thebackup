![TheBackup. Account backup and recovery for cPanel and WHM.](brand/banner.png)

# TheBackup

TheBackup 0.1.0 is an early release by Konstantinos Botonakis, licensed under [MIT](LICENSE). It uses a Go service and [restic](https://restic.net/) to store recovery points in a separate repository for each hosting account. Encryption is optional and off by default.

**This is an early release. Keep your existing backups and recovery process in place.** It runs on one real WHM and cPanel server, next to JetBackup. There it has taken scheduled backups, restored files, email and MySQL databases with undo, deleted and brought back a complete test account, removed the backups of a deleted account and delivered its email alerts.

These parts have only been tested in containers with simulated cPanel programs, not on a real server:

- Bringing accounts back on a different server, and cloning to a standby server
- Second copies on SFTP and S3 storage
- Restoring DNS records, certificates, FTP accounts, cron jobs and forwarders one by one
- PostgreSQL databases and reseller access
- Removal, and the first installation on a fresh server

The service runs as root. The code had an internal security review in December 2026, not an independent one. [Compatibility and release status](#compatibility-and-release-status) lists what is missing.

## Install

You need a server with cPanel, WHM and the Jupiter theme, on a 64-bit Intel or AMD processor. Run this as root:

```sh
cd "$(mktemp -d)"
url=https://github.com/konstantinosbotonakis/thebackup/releases/latest/download/thebackup-linux-amd64.tar.gz
curl -fsSLO "$url" && curl -fsSLO "$url.sha256" && sha256sum -c thebackup-linux-amd64.tar.gz.sha256 &&
  tar -xzf thebackup-linux-amd64.tar.gz && ./thebackup-*/install.sh
```

The package contains everything, including the backup engine. Then open WHM, search for **TheBackup** and choose the accounts. No account has backups until you choose it. JetBackup and other backup tools can stay installed.

### Update

```sh
/usr/local/thebackup/thebackup update
```

Add `--check` to only see whether a new version exists. The command downloads the newest release from GitHub and compares it with its checksum. Accounts, settings, keys and backups stay as they are.

- If a backup or restore is running, the update stops and changes nothing. Add `--now` to interrupt the running work instead.
- If the new version does not start, the previous one is put back and started again.
- The service itself never connects to GitHub. It only happens when you run this command.

Running `install.sh` of a newer or the same package does the same without a download. It also repairs damaged program files.

### Remove

`/usr/local/thebackup/uninstall.sh` removes the program and its pages. Settings, keys and backups stay in `/etc/thebackup`, `/var/lib/thebackup` and your storage places.

## What you can do

In WHM, choose which accounts have backups. Then open an account, take a backup, set an hourly, daily, weekday or monthly schedule in your time zone and choose how many recovery points to keep. Open **Details** to protect a recovery point from automatic expiry, add a private note or browse its account package. Select several accounts to queue backups or integrity checks. A server administrator can also download individual package files, including database dumps, for inspection.

In cPanel, browse a home directory by date, compare two versions or recover a file from before a change. **Restore a copy** creates a folder named `TheBackup-…` in the account's home. Review the result in **Activity**. Links and special files are skipped and the job reports a partial restore. A failed or cancelled copy can leave a partial folder. A prepared download is available to the requesting user for 30 minutes.

### Find your way around

| Menu | What you find there |
| --- | --- |
| **Backups** | Whether the account is safe, where its copies are and the days you can go back to. Open a day to restore, browse or download it. |
| **Activity** | What happened with this account. WHM administrators also see the **Whole server**. |
| **Storage** | Save locations and, for WHM administrators, the **Recovery vault**. |
| **Settings** | The schedule, how long to keep backups, alerts and permissions. **Backup jobs** holds additional and shared jobs. |

Use the account name at the top right to switch accounts or open **All accounts**. Less common actions are under **More**. After a refresh, the panel returns to the same page and account in that browser tab.

The main page says that an account is safe when the last backup succeeded, a schedule is active, a copy exists away from the server and no copy is behind. TheBackup records the time of each copy from this version on. An existing copy shows as empty until the next backup or **Update the copies** finishes. Shared jobs count towards the schedule after their first backup of the account.

### Languages

The panel is in English and Greek. It opens in English. Use **EN** or **ΕΛ** at the top right to switch. The browser remembers the choice separately for WHM and cPanel.

Every text is in `panel/i18n/el.json` and `panel/i18n/en.json`. The service writes its messages in English, and `panel/i18n/service.el.json` holds their Greek translations. A message without a translation appears unchanged. `go test` fails when a text is missing in either language, is no longer used, or when a new service message has no translation. The command line stays in English. Email alerts contain both languages, English first.

### Reseller access in WHM

Only a server administrator can link a reseller to a customer. Start in **Accounts → Reseller defaults**. These rules apply to linked accounts only. **Allow** and **Deny** can be overridden for individual accounts. **Never** blocks the action across the server. If you remove a **Never** rule, saved exceptions take effect again.

Select the customer and open **Settings → Reseller access**. Check the current cPanel owner, choose which permissions to inherit or override, then select **Review permissions**. Check the list before granting access. If ownership or the defaults change while you are reviewing them, start again.

Every linked reseller can see recovery history and activity for that account. The built-in rules allow home browsing, comparison, separate copies and home downloads. On-demand backup follows the customer setting unless you override it. The reseller and customer share an hourly limit. Other recovery actions start disabled.

- Home copies, downloads and in-place recovery require browsing. **Home backups may contain private messages, credentials and keys.** Turning off email recovery does not remove these files from a home copy.
- For each database engine, you can allow a restore to a new database without allowing a dump download, or allow downloads alone. Replacing a live database and undoing that change require both copy and replacement permissions for that engine. Database users and grants have a separate permission.
- Check the separate controls for messages, mailbox settings, mailbox restrictions, both types of forwarder, default addresses, global email filters, mailbox filters, DNS, SSL, FTP and cron. Reapplying restrictions also requires permission to restore mailbox settings. A customer’s self-service permissions do not grant these rights to a reseller.

Choose **Revoke access** to unlink the reseller. The service checks both identities and current ownership. A transfer does not give the new owner access. A grant change invalidates that reseller’s pending work, reviews, undo requests and download links for the account. Changing server defaults does this across linked accounts. A restore already applying changes may finish. Revocation cannot recall files already sent or copied. Update the recovery vault after changing permissions.

### Backup jobs in WHM

The default job still captures a full account or its enrolled server directory. In **Settings → Backup jobs → New job**, give the job a name and choose its contents. Clear **Full account** to select home files, mailbox settings, email messages, forwarders, default addresses, global email filters, mailbox filters, MySQL or MariaDB, PostgreSQL, database users for each engine, DNS zones, SSL files, cron jobs, FTP accounts or account settings. The component choices use cPanel’s package layout. Confirm that your cPanel version produces the expected files before relying on them.

For a website-only job, select **Home files** and put `public_html` in the inclusion list. Enter `public_html/cache` and `**/*.log` on separate lines in the exclusion list to skip that directory and matching log files. Include paths are literal. Exclusions accept wildcard patterns. Paths are relative to the account home or the selected server directory. Do not start a path with a slash. Home files and email messages are separate component choices. A missing inclusion path or missing requested component fails the job.

In an individual or shared job that includes messages, select **Exclude Trash, Spam, Junk and Drafts** to skip those top-level mail folders and their subfolders. The match ignores case and also covers `Draft`. It keeps `Spamhaus` and `Archive/Trash`. Other names, including translations, stay in the backup. This option is off by default. It affects future runs only. These recovery points are **partial**. Keep an unfiltered job for full account recovery.

cPanel first stages the mail in the private account package. For Maildir++, TheBackup removes the selected folders from that copy and filters the subscription list. For mdbox, messages from different folders share files. TheBackup uses Dovecot 2.4 to rebuild each mailbox into empty storage as the account user and checks the retained folders and message metadata before publishing. Allow extra temporary disk space for the largest mailbox. Avoid path exclusions that match mail storage or index files, especially broad `*.log` rules. They can make the remaining mail unreadable.

For **MySQL / MariaDB** and **PostgreSQL**, choose which databases to include for each engine. **Only selected** keeps the list fixed. **All except selected** includes new databases automatically. A maximum size applies to each database separately. Leave it blank or set it to zero for no limit. The limit uses cPanel’s reported disk usage in MiB, before compression.

TheBackup checks the account’s database list before and after packaging. If an explicitly included database disappears, a required size is unknown, the selected set changes during capture or a filter leaves no eligible databases, the job stops. Check the rules in **Edit** and try again. A change to the set of databases included by a filter starts a separate retention history.

Allow staging space for all databases of the selected type. cPanel may write all their dumps to the private staging area. For a component job, TheBackup keeps only the selected account's dumps and verifies the stored file list. This also applies when you choose **All databases**. Native account-wide grant scripts stay out of these jobs.

To save logins and privileges, select **MySQL / MariaDB users** or **PostgreSQL users** in the job. A users-only job does not need a database dump. If you also apply a database name or size filter for that engine, the inventory includes only logins with access to the selected databases and only their matching grants.

A full account backup keeps the native package, which can contain credentials. It adds a separate user inventory when cPanel can supply it. If the inventory is unavailable, the full backup can still finish. Choose a dedicated user component when you need the job to fail on an unreadable inventory.

Use **Add schedule** for each run time. A job without a schedule runs manually. Enabled jobs can catch up a missed time on the same local day. If several schedules for one job are due at once, they produce one capture. Different jobs take turns when the previous operation finishes.

**Copy to…** lets an administrator select other enrolled accounts by account name, domain, owner or hosting package. Each copy starts paused with its own storage and history. For named database rules, TheBackup substitutes the destination account’s cPanel prefix and checks that each resulting name exists. It skips accounts where it cannot confirm the match. Review paths, databases and retention before resuming each copy. Future edits to the source job do not change the copies.

**Partial** recovery points contain selected components or use file, database or mail exclusions. A partial backup never counts as a full backup on the account overview. Only the available recovery actions appear. A partial point can be staged for inspection, but cannot be used to recreate a missing account. Compare partial file sets only when the same job and path rules produced them.

Each job has its own retention settings. A selection change starts a separate retention history. Removing a job leaves its recovery points in the repository. The account’s default expiry rules do not delete recovery points from named jobs. Review older histories when planning storage capacity.

### Protect a recovery point

In WHM, open **Backups → Details** and select **Protect this recovery point from automatic expiry**. Choose **Until I remove protection** or **For a number of days**. A timed protection lasts 1 to 36,500 days from the moment the server saves it. WHM displays the deadline in your browser’s time zone. Use **Keep until** when editing a note without restarting the clock.

Once protection ends, the next retention check applies the job’s usual rules. The deadline itself never deletes a backup. This setting protects against TheBackup’s automatic rotation. S3 Object Lock provides a separate storage guarantee and keeps its own deadline. A recovery vault preserves each protection deadline, including when rebuilding from a secondary copy.

### Backup formats and downloads

Choose **Backup format** in WHM **Settings** for the default job, or in the editor for an individual or shared job. Existing jobs keep their incremental format.

| Format | What the repository stores | When to use it |
| --- | --- | --- |
| Incremental | File snapshots with block reuse | Routine backups. Prepare a tar or gzip archive when needed. |
| Archived (.tar) | A browsable snapshot and a verified tar file | Keep a ready-to-export package without gzip processing. |
| Compressed (.tar.gz) | A browsable snapshot and a verified gzip-compressed tar file | Keep a smaller download for compressible data. |

An archive uses the exact files in the filtered snapshot. The service streams it into the repository and reads it back to check its size and SHA-256 digest. This costs additional storage, CPU and repository traffic. Already compressed content may gain little from gzip. The archive and file tree share a recovery point, pin and expiry. Changing the format starts a separate retention history.

In **Recovery points**, an administrator can choose **Download archive** for a full account, a partial selection or a server directory. A stored archive shows its size and SHA-256 digest. Selecting a different format builds a new download from the file tree. Account users and authorised resellers can choose **Download home** for the home files saved in that recovery point. They cannot request the full account package.

**Exported files are unencrypted.** Keep them private. Only the requesting operator can fetch a prepared download in **Activity**, for up to 30 minutes. Offline exports stay in the administrator’s private staging directory until removed.

Links inside a home folder are kept as they are, also when they lead outside it, such as cPanel’s own `access-logs`. Archive creation rejects unsafe paths, files placed below a link, links in the other parts of an account package, and unsupported file types. A rejected archive job does not publish a recovery point. Check the source and use incremental backups if you need to preserve such entries. If a previously stored archive goes missing, file recovery remains available. Check the repository before relying on its contents or rebuilding a primary.

### Encryption

New backups are not encrypted unless you choose it. They open on any server without a key, even if the original server is lost. Anyone who can read the files in that storage place can open them too, including websites, databases, email and passwords. Transfers over SFTP and HTTPS are encrypted either way.

- To encrypt from the start, tick **Encrypt these backups** under **More options** when you choose accounts, or when you add a second copy. On the command line, add `--encrypt` to `enrol`, `enrol-directory` or `add-copy`. Accounts enrolled automatically by a shared job start without encryption.
- To change it later, open **Storage**, select the place and choose **Encrypt** or **Remove encryption**. Each place has its own setting. Existing backups stay where they are and nothing is copied again.
- Encrypted backups open only with this server’s key. Keep a recovery vault for them, or they are lost with the server.
- Encrypting later stops new readers. Someone who already had access to the files may still be able to open them. Add a new encrypted copy if that matters.

Repositories always use restic’s own format, so the files on the storage are not a plain folder of websites. Without encryption the repository also accepts an empty password. Repositories created before this option stay encrypted until you change them. A read-only storage place must be active before you can switch.

To open an unencrypted backup without TheBackup, install [restic](https://restic.net/) and use the address shown in **Storage**:

```sh
restic -r "$ADDRESS" --insecure-no-password snapshots
restic -r "$ADDRESS" --insecure-no-password restore latest --target /root/recovered
```

The restored folder contains the cPanel account package, with the home folder and the database dumps.

### Choose which accounts have backups

Every cPanel account starts without backups. In WHM, open **Accounts → Choose accounts**.

1. Tick the accounts that should have backups. **All** ticks every account in the list. Suspended accounts and accounts awaiting a recovery review cannot change here.
2. Choose how often. **Every night at 04:00** keeps 7 days, **Every 12 hours** keeps 7 days and **Every Sunday at 04:00** keeps 4 weeks. **Only when I ask** runs nothing on its own and keeps every backup. Times use the browser's time zone. Under **More options**, choose another destination or encryption.
3. Check the summary and choose **Start**. The first backup of each account joins the queue at once.

To stop, open the same window and untick the account. TheBackup cancels its waiting backups, stops a running one and makes no new ones, also from shared jobs. Existing backups stay and can still be restored. When you tick the account again, it continues with the same backups. The schedule you choose replaces the old one, and the account keeps its own retention.

Accounts created later also start without backups. Tick **New accounts too** to switch them on automatically with the same settings. TheBackup looks for them every five minutes and compares the creation date that cPanel records, so an account transferred with an older date stays off. A failure appears beside the account in the same window.

### Accounts deleted from cPanel

When an account no longer exists in cPanel, its backups stay and its schedules stop. **Accounts** shows it as deleted. From there you can bring it back, keep its backups forever or delete them at once.

To let backups go by themselves, choose **Change** beside **When an account is deleted** at the end of the list. Nothing is deleted until you do.

1. **Delete them after a while** removes every backup of a deleted account after 30, 90, 180 or 365 days. **Let TheBackup ask me** sends one email per deleted account and removes nothing. **Keep them forever** is how it starts.
2. Tick deleted accounts that must stay.
3. Check the summary and the email address, confirm and choose **Start**.

The time counts from the moment TheBackup first saw that the account was gone, not from the age of the backups. It looks every five minutes. Nothing goes before the mail server accepted a warning email and seven more days have passed. If the email cannot be sent, the backups stay and the page says so. A new rule, or an account you no longer keep, starts with a new email and another seven days. If the account comes back, the clock stops and starts from zero the next time.

Backups go from every storage place, second copies included. TheBackup first checks that the account and its home directory are really gone and that it can read every copy. If one storage place is offline, nothing goes anywhere, and it tries again later. Changing the rule or keeping an account also stops a removal that still waits in the queue. After an interrupted removal it continues on its own when a rule is active. Protected backups stay, and so does the account while it has any. Read-only storage and storage with Object Lock block the removal. An account that returned from another server first needs **Resume automatic expiry**.

When the last backup is gone, the account leaves the list. TheBackup removes its job history and storage cache, and keeps a small record of the account in `/var/lib/thebackup/retired`, its key and the empty repository. A new account with the same username gets a new repository beside the old one. The rule is stored in `/var/lib/thebackup/deleted-accounts.json` and does not move to another server with the recovery vault.

A username that cPanel already gave to a new customer is not covered. See [Expire backups from a disconnected history](#expire-backups-from-a-disconnected-history).

### What customers see in cPanel

The TheBackup icon appears in cPanel under **Files** for accounts with backups. An account that was never switched on does not get the icon, and neither does one that went off before its first backup. After you switch an account off, its customer keeps the page and can still bring back older backups.

The page asks one question at a time: what to bring back, from when, which mailbox or database, and how. Files go back to their original place after a comparison, into a separate folder or to the customer's computer. Email restores add only missing messages. A refresh continues at the same step.

New accounts start with the permission to restore files, email messages and databases. To change it for one account, open **Settings → What the customer can do**.

| Choice | The customer can |
| --- | --- |
| Look and download files | Browse, download and copy files to a new folder |
| Also restore | Also restore files, email messages and databases in place |
| Also back up and restore settings | Also make one backup an hour and restore DNS, SSL, cron and FTP |

**Each permission separately** holds the individual permissions. They also apply to programs that run as the account, so a compromised website can use them.

Replacing a MySQL or MariaDB database works while the website is running. Before it starts, the customer sees the risks and has to accept them. Orders and changes made after the backup no longer show, new orders can reuse old numbers, and someone buying at that moment can lose their order. Maintenance mode avoids the last one. The previous data stays in a second database, and undo works for 24 hours. A restore needs room for one more database in the hosting plan. PostgreSQL still needs every connection to the database closed.

TheBackup sets the cPanel feature `thebackup` for the accounts that show the icon and checks it every five minutes. To hide the icon for one account, set this feature to off for that account in WHM. TheBackup keeps that choice. Uninstalling removes the settings it made.

### Shared jobs across cPanel accounts

In WHM, choose **Settings → Backup jobs → New shared job**. One job can follow a hosting package or a reseller as customers move between plans. You can create a job before enrolling the first account. Only server administrators can manage shared jobs, saved filters and tags. Server directories and accounts awaiting disaster recovery approval stay outside the selection.

1. Choose active accounts, suspended accounts or both. To select all enrolled accounts with that status, tick **Include every account with this status**.
2. Otherwise add rules. For example, choose **Owner** and enter `partner`. Use **Or add a rule** to include the `vip` tag as an alternative. Then choose **Add AND group** and set **Hosting package** to `shop`. This selects accounts on `shop` that belong to `partner` or have the `vip` tag. Use **Edit tags** on each account to assign tags.
3. Choose **Preview accounts**. Check any names the service could not verify. A preview never creates repositories. For a manual run, **Review and run** checks the list again before queuing work.
4. Choose the components, file rules, schedules, priority and retention. For individual databases, enter the suffix after the account prefix. For example, `store` selects `alice_store` for Alice when cPanel reports the prefix `alice_`.

Names, owners, packages and tags match exact values. Primary domains ignore case. **First character** accepts a range such as `a-f`. **Name expression** uses Go’s [regular expression syntax](https://pkg.go.dev/regexp/syntax). The disk and inode rules use [cPanel’s local quota report](https://api.docs.cpanel.net/specifications/cpanel.openapi/quota/quota-get_local_quota_info). Enter disk limits in bytes. Zero usage can mean that quotas are disabled, so the service treats zero or missing usage as unknown. An unknown value cannot satisfy an inclusion or exclusion rule.

**New matches** defaults to **Only enrolled accounts**. To enrol new active accounts on each run, choose a storage profile. Each new match gets a separate repository and key. Existing accounts keep their current storage. Automatic enrolment never grants reseller access. A changed destination or account identity invalidates the previous review. Do not rely on new repositories until you have backed up their keys in the recovery vault and stored the vault key separately.

Choose **View run** after starting a job to follow that backup or clone. **Settings → Backup jobs → Run history** lists active runs, pending schedules and up to 100 finished runs on this server. Search by name or run ID. **Needs attention** includes partial results, clones awaiting review and failed notifications. Expand a run to see account totals, attempts, size and whole-job hook results. Times in WHM use the browser’s time zone.

Each account runs through its own queue. Check **Activity** for an individual result. A job edit, pause or membership change can cancel a waiting capture. The worker checks membership again before publishing the point and before applying retention. Removing a job leaves its backups in place. Selecting suspended accounts allows an administrator to back them up without enabling login. Components that require cPanel user APIs may be unavailable during suspension.

**Duplicate** opens a paused copy with the same rules, storage profile and schedule. Give the copy a unique name. Each job has its own run history and retention. Both jobs still use any saved filters they share.

#### Run after another job

In **Backup jobs**, edit the job you want to run second. Under **Schedules → Run after another job**, choose a shared backup or clone. Set **Start delay** to zero for an immediate start or enter a delay in minutes, hours or days, up to 366 days. For example, schedule a nightly backup and set a clone to start 30 minutes after it succeeds. Calendar times on the second job still run independently.

Only scheduled runs can start the next job. **Review and run** starts just the job you choose. Every matched account must finish successfully and every whole-job hook must pass. A clone handoff counts as successful when the receiving server reports **Review** for all accounts. Check the destination before directing traffic to it.

The delay starts after the last whole-job hook. At the end of the delay, TheBackup checks the next job’s account selection again. Editing or pausing either job cancels the pending link. Resuming the job allows future runs. Remove the link before deleting the preceding job. A chain cannot lead back to a job already in that chain.

Open **Run history** and expand the preceding run to see when each linked job is due, why it stopped or which run it started. Pending links survive service restarts on this host. A vault import preserves the schedule definitions with jobs paused and leaves pending runs on the original host.

#### Reuse a selection

Open **Settings → Backup jobs → Account filters → New filter**. Name the selection, add rules and choose **Review filter**. The preview includes eligible accounts that have yet to enrol. Save the filter and choose **Use in job**, or choose **Saved filter** when adding a rule to an existing job. The job’s own account status still applies.

While editing a job, **Save as filter** saves its selection and replaces the rules in the editor with a link. Save the job to keep that link. A filter can contain several groups of rules. Only jobs can link to saved filters.

Search the library by filter or job name. Before you save a change, check who will join or leave each linked job, including paused jobs. The review also identifies new repositories that the next run could create. The service checks the selection again when you save. A changed review requires a fresh confirmation.

Changing rules clears the last match report and invalidates queued captures made under the old rules. A capture still packaging files must pass another check before publishing a recovery point. The schedule keeps its last run time. Renaming a filter leaves pending work and reports intact. To remove a filter, first unlink it from every job.

Update the recovery vault after making changes. A vault import restores the library and its links with all shared jobs paused. Review the current members, destination and retention before resuming each job. A due schedule can start immediately after you resume it.

### Clone accounts to a standby server

A clone job reads the current accounts on the source server and creates or updates accounts on another cPanel server over SSH. It runs independently of backup retention. Keep separate recovery points so you can recover older data.

**Use isolated lab servers and synthetic accounts.** A restore can start websites, email, DNS and scheduled tasks. Block outside traffic and mail delivery on the standby before the first run. Suspension happens after the restore. Use only a source you trust with root access. cPanel describes [restricted restore](https://docs.cpanel.net/whm/scripts/the-restorepkg-script/) as experimental. It can skip components, including addon domains and aliases, and cannot guarantee that a package is safe.

#### Pair two hosts

Pair only servers that you control. A paired source chooses the hosting plan and the owner of the accounts that it creates here.

Install the same TheBackup build on both hosts. In this example, `east` identifies the source on the receiver, `my-ssh-alias` is the source administrator’s SSH alias for the receiver and `standby` is the name WHM will show.

1. As root on the receiver, run `thebackup clone-allow east --refresh alice`. The usernames after the source label form the complete allowlist. Omit `--refresh` for creation only. Repeating the command replaces that source’s allowlist and refresh permission.
2. Use a dedicated SSH key. On the receiver, prefix the corresponding public key in root’s `authorized_keys` with `restrict,command="/usr/local/thebackup/thebackup clone-receive east"` and a space. Keep the private key on the source. Never grant this key an unrestricted shell.
3. On the source, configure `my-ssh-alias` in root’s OpenSSH configuration with the correct host, port, identity file and `IdentitiesOnly yes`. Verify the receiver’s host key independently and pin it in root’s `known_hosts`. Run `thebackup clone-add standby my-ssh-alias`. The panel only sees the destination label, pairing revision and refresh permission.
4. To stop new transfers, use `thebackup clone-disable standby` on the source or `thebackup clone-deny east` on the receiver. Revoke the dedicated key when retiring a pairing. A transfer already handed to cPanel can still finish.

Pairings, SSH keys and receiver receipts stay on the original hosts. The recovery vault saves the job definitions. After a vault import, establish the pairing again, edit the paused job and review the current accounts before enabling it.

#### Create and check a job

1. In WHM **Settings → Backup jobs → New clone job**, select the accounts and choose **Preview accounts**. Shared filters, new account enrolment and schedules work as they do for shared backup jobs. Selecting automatic enrolment also creates a backup repository for each new match.
2. Choose a paired server. Leave refresh off for the first run if you only want to create accounts. A refresh requires permission at both ends. The destination checks the source pairing, account identity, owner and primary domain against its previous receipt. A matching username alone cannot authorize an update. The receiver refuses accounts enrolled in its own TheBackup service.
3. Choose the contents. Panel settings are required. Each database engine includes its users and grants. To copy email settings without messages, leave **Email settings** selected and clear **Email messages**. Cron starts unchecked. Home exclusions accept a relative path, a filename pattern such as `*.log` or a pattern such as `**/cache`. Unsafe links and special files are skipped and counted.
4. Set destination owner and package overrides if required. The source server stays in service. Check the schedule before saving because a due job can start immediately. Type the receiving server’s label to enable the job. For a manual run, choose **Review and run**, check the matched accounts and confirm the destination again.
5. Check each account in **Activity**. **Review** means that the receiver found the account and verified its identity and requested settings. Read cPanel’s transfer report on the receiving server. Verify website content, mailbox access, databases, certificates and routing before directing any traffic to it.

Cloning uses a fresh [account package](https://docs.cpanel.net/whm/scripts/the-pkgacct-script/) and sends changed 1 MiB blocks. Both hosts check the archive and its SHA-256 digest. The receiver encrypts cached blocks with AES-256-GCM in `/var/lib/thebackup/clones/USER/blocks` and stores the per-account key separately in the root-only `/var/lib/thebackup/clone-peers/` directory. Both are on the receiving host. A root compromise can expose both. The receiver writes a private, readable cPanel package for the restore, then removes it after confirmation. Use encrypted disks on both hosts. Allow space for packaging, the transfer file and the restored account. An interrupted transfer can reuse complete blocks on the next run. A refresh uses `restorepkg --restricted --skipaccount` and can leave destination-only files in place. There is no automatic traffic switch, reverse synchronisation or guarantee of a consistent snapshot while applications are writing.

#### Resolve an uncertain handoff

The receiver records a pending receipt before invoking cPanel. While it is pending, the receiver retains the private package for inspection and refuses further transfers for that account. On the receiver run `thebackup clone-status east alice`. Compare its `Run` value with the job in Activity and inspect the cPanel log. Wait until cPanel has stopped working on that transfer.

- If you have verified the resulting account, run `thebackup clone-resolve east alice RUN --confirm-verified` with the full run identifier.
- If the first creation attempt left no account, use `thebackup clone-resolve east alice RUN --confirm-no-account`. This option cannot release an established clone.

Resolution removes the retained staging package and records your check. It never invokes a restore. The next manual or scheduled run checks the current identities again.

### Storage in WHM

**Settings** shows where an account’s backups are saved, with the full address of the main backup and each copy. Only a WHM root administrator sees addresses or changes storage. The built-in **local** location uses `/var/lib/thebackup/repositories`. A local copy shares the server’s failure risk, so keep an independent copy off site.

1. Open **Settings → Add a second copy** for an account, or **Storage → Add save location** to prepare a place for later. TheBackup asks one question at a time.
   - **Hetzner Storage Box.** Turn on **SSH Support** for the box at Hetzner, then enter its username and password. TheBackup fills in the address and port 23, and compares the server’s fingerprint with the [list Hetzner publishes](https://docs.hetzner.com/storage/storage-box/general/).
   - **Another SFTP server.** Enter the server, port and login. Compare the fingerprint with the one from your provider before you continue. You can add TheBackup’s public key yourself instead of entering a password.
   - **S3 storage.** Enter the endpoint, bucket, region and access keys. TheBackup lists the bucket before saving. The keys stay in `/etc/thebackup/storage-credentials`, readable by root only. Use **Update keys** to replace them.
   - **Folder on this server.** Choose a folder that only root can write to, preferably on another disk.

   An SFTP password is used once to add TheBackup’s own public key to `.ssh/authorized_keys`. It is not stored. **More options** changes the folder and the name. TheBackup tests the connection before it saves anything. If a step fails, that step shows the reason from the server. **Remove** forgets an unused location and leaves its files in place. **New subfolder** creates a separate `thebackup-NAME` folder with its own limits under an existing location. You can still define locations by hand in `/etc/thebackup/destinations`, including SSH aliases from root’s configuration.
2. **Add a second copy** creates a new repository with its own key, without restarting the service. Locations that are already connected appear first. If you encrypt the copy, back up the updated recovery vault and keep its key separately.
3. Choose **Copy existing backups now**, or **Sync copies** later. Check **Activity** for the result, then **Storage → Check storage** for the identity and recovery point count. A successful connection only confirms that the repository opens and its metadata can be read. Use **Settings → Check all data** to read every block in the primary.
4. To recover when the primary is unavailable, choose **Recovery points** beside the secondary. Select a point, choose the archive format and collect the download in **Activity** within 30 minutes. Only the requesting administrator can fetch it. For accounts on a disaster recovery hold, use the offline commands below.

**Check storage** uses restic’s raw-data statistic for bytes referenced by snapshots. Provider billing may also include indexes, unused packs and retained object versions. For newly created repositories the service records the repository ID and rejects an unexpected ID even if the password works. Older repositories without a recorded ID are labelled accordingly.

| Access | Effect on operations through TheBackup |
| --- | --- |
| Active | Allows new backups, inspection, recovery, replication and configured expiry. |
| Read-only | Allows inspection and recovery without writing repository locks. Blocks new captures, normal replication, expiry and compaction. An offline rebuild can read a held account’s secondary into a fresh primary. |
| Disabled | Stops repository access and removes the destination from enrolment choices. Files already prepared for download retain their usual expiry. |

#### Check capacity and limit new writes

Only WHM administrators can measure remote usage or set limits. Opening **Storage** reads local configuration and disk usage. Remote checks run on request or before a write with an active limit.

| Location | What WHM measures | Limit in **Edit destination** |
| --- | --- | --- |
| Local | Free space on the volume holding the destination | Percentage used |
| SFTP | **Check capacity** asks the server for space available to the SFTP user. A new folder can show the parent volume until its first backup. | Percentage used |
| S3 compatible | **Measure usage** counts current objects and their bytes under the selected account’s repository prefix. | MiB per repository |

A disk threshold uses the volume’s total space minus space available to an ordinary user. This counts reserved space as unavailable. For SFTP, configure root’s SSH alias with a verified host key and create the remote base directory first. The server must support `statvfs@openssh.com`. TheBackup requests the SFTP subsystem without running a remote shell. A missing host key or unavailable reading stops a write that depends on the check.

For S3, a budget of `10240` means 10 GiB for **each** repository under that destination. Measurements include packs, indexes and other current objects in that prefix. Older object versions, incomplete multipart uploads and provider fees are outside the count. The provider may charge for [ListObjectsV2](https://docs.aws.amazon.com/AmazonS3/latest/API/API_ListObjectsV2.html) requests. A check reads up to 1,000 pages of 1,000 objects, with a 60-second timeout. Incomplete listings block writes when a budget applies.

Change settings between jobs. The lowest nonzero parent or child limit applies. Zero removes the limit at that level. Connection limits apply per restic operation. WHM’s queue settings control how many jobs can run together.

TheBackup checks usage before creating repositories, capturing backups and copying data. At or above the limit, new writes stop. Existing points remain available for recovery if the destination allows reads. A transfer already underway can cross a threshold, and the provider may report delayed usage. Leave enough headroom for the largest transfer. If a secondary copy reaches its limit, check **Activity** for the primary backup result. Resolve the space issue, then run **Storage → Sync copies**.

Access modes alone cannot give a backup provider-enforced protection. Keep repository maintenance separate from unlocked reads. If an endpoint changes on the server, review its settings and existing repositories before resuming enrolment. Existing accounts keep their stored repository addresses. The configuration vault uses its own destination and schedule.

### Protect S3 recovery points

**A Compliance lock is irreversible until it expires.** A version can continue to incur storage charges even after a newer upload or a delete marker hides it. Keep the encrypted recovery vault and its key separately. Losing the repository key makes protected data unusable.

1. Prepare a dedicated S3 prefix with versioning enabled, a default **Compliance** retention rule and no active lifecycle rules. Check this at the provider. TheBackup leaves bucket settings unchanged. Governance mode cannot meet this requirement.
2. In **Storage**, edit the destination. Set **Object Lock minimum (days)** and confirm the cost warning. Save the settings and refresh the recovery vault. Zero leaves the choice to the parent. The longer parent or child period applies. A saved period can only increase.
3. Enrol a new repository there or add a secondary. Use a fresh prefix with no unversioned data. Existing repositories need a recorded identity and versioned, Compliance-protected files. Setting a policy alone does not establish that a previous backup has protection.
4. Run a backup. Under **Storage → Protected sets**, select the new set and choose **Verify set**. Check the minimum protection date and perform a test recovery. A partial job or an unverified index needs investigation.
5. For a job that must have a protected destination, set **Require S3 Object Lock (days)** in **Backup jobs** or the default account’s **Settings**. The worker checks for an active, compliant destination before reading the account. In a shared job, each account must qualify independently. A zero job setting still honours destination protection.

The job editor adds 20% to the longest daily, weekly or monthly retention window and rounds up. It uses seven days per week and 31 per month. Seven daily points require at least nine days when a job lock is specified. **Last** counts points and has no fixed duration. Allow for infrequent schedules, missed runs and manual backups when choosing the lock period.

Each protected backup, sync or compaction checks the repository and records the exact S3 versions of its configuration, encrypted keys, indexes, data packs and snapshots. TheBackup extends short locks on reused files and protects an encrypted recovery index. The longest applicable window covers shared files. Repeated runs can therefore extend retention and incur additional object requests. Check provider charges and limits first. TheBackup never requests a retention bypass or removal of an earlier version.

The S3 credentials need the usual repository permissions plus bucket versioning, Object Lock and lifecycle inspection, listing object versions, reading specific versions and reading and extending object retention. See [S3 permissions](https://docs.aws.amazon.com/AmazonS3/latest/userguide/using-with-s3-policy-actions.html) and [Object Lock](https://docs.aws.amazon.com/AmazonS3/latest/userguide/object-lock.html). Ordinary repository operations stop if a locked destination loses Compliance mode or reports active lifecycle rules. An explicit provider response that lifecycle inspection is unsupported leaves that check to the operator. Access denial stops the operation.

#### Recover when current objects are missing or damaged

WHM administrators can use **Storage → Protected sets** for a primary or secondary repository. Choose a set created before the incident, verify its encrypted index and select a recovery point. **Choose archive → Prepare download** rebuilds the repository in a private local directory, verifies its identity, checks all stored data and compares the recovery points with the index. Collect the archive from **Activity** within 30 minutes. The download is unencrypted. Customers and resellers cannot list or use protected sets.

The same recovery is available to root on a replacement host after importing the vault. The following commands list the sets, inspect one and recover a snapshot to a new private location. Replace the capitalised identifiers with the full returned IDs. For a secondary, append its label to each command.

```sh
thebackup locked-sets USER
thebackup locked-points USER SET_ID
thebackup recover-locked USER SET_ID SNAPSHOT_ID
```

An independent staging copy requires space for the whole encrypted set and the recovered files. No command above replaces current objects or removes delete markers. Read-only storage permits this workflow. Disabled storage blocks it. A set can remain recoverable after the guaranteed period ends if all its versions still exist.

One protected set supports up to 250,000 repository files and a 64 MiB encrypted index. Version discovery reads up to 100 pages of 1,000 versions and delete markers. These are safety bounds. Check **Activity** for any failure and keep a separate recovery copy.

### Managing the queue

WHM administrators can open **Activity → Whole server** to see work across accounts. Select an account name to check its activity. For a waiting job, you can change priority, pause, resume or cancel it. A customer or reseller can cancel their own request in **Activity** and have one request waiting per account.

Under **More → Server limits**, choose how many jobs can run at once and how many of those can be backups or clones. Both limits default to two. The service runs one job per account at a time. Pausing new starts lets running jobs finish and keeps accepting scheduled and manual requests. The server remembers the pause after a restart.

Use **Settings → Queue policy** for the selected account. Choose a default priority for each type of work. A ready job gains one priority level every 15 minutes until it reaches high priority. Within a level, the oldest request runs first. You can override backup priority or disable retries when editing a named job.

Automatic retries start disabled. Set up to three additional attempts for eligible backup and secondary copy failures. The first delay defaults to 60 seconds and doubles after each failed attempt. **Retry now** skips the remaining delay. A failed secondary copy retries from the existing primary backup. Restores, retention and integrity checks never retry automatically. If the service stops during a backup, refresh the catalogue and check secondary copies before starting another run.

Set a run time or full backup age to show warnings in **Queue**. A partial backup cannot clear an overdue full backup warning. These warnings use the local catalogue. If you have changed a repository outside the service, refresh its catalogue in **Settings**.

### Fair use between accounts

One account cannot use up what all accounts share:

- Each user can have 32 open connections to the service. Root has no limit.
- One worker stays free for the administrator's jobs and the schedule, if there are at least two. A customer or reseller gets one worker at a time.
- Restores and downloads that a customer or reseller starts stop after three hours. The administrator's jobs keep the usual limit.
- Customer downloads leave more free disk space than backups do.

Backups read files by name, and restic takes those names as arguments. On a server without CageFS or `hidepid=2`, other users can see them in the process list while a restore runs.

### Recent jobs and history retention

WHM server administrators can open **Activity → Whole server** to search finished operations by username, job name or ID. Choose **Needs attention** to find failures, interrupted operations, clone handoffs awaiting review and hook issues. Select the account to open its activity. The initial window shows the last 48 hours.

Open **History retention** from **More** in **Activity → Whole server** or in **Settings**, or from **Backup monitoring**. Each setting applies across the server.

| Setting | What it controls |
| --- | --- |
| Activity history | Days after an account operation or shared run finishes. Old last-run summaries expire too. |
| Cleared alerts | Days after the alert closes. Open incidents and the delivery state used to prevent duplicate email stay in place. |
| Recent jobs | Hours to show in the queue history. Zero shows all retained activity. Changing the window leaves the underlying records alone. |

Age-based cleanup starts off. Set either day count to zero to disable that rule. The existing limits of 100 jobs per account, 100 finished shared runs and 100 cleared alerts still apply. The service keeps pending linked schedules separately from that limit.

Choose **Preview changes**. Check the counts before choosing **Save and apply**. An administrator must review a new preview if another edit or a change to the eligible records invalidates it. Removing history is permanent. The service checks again at startup and hourly. **Pause automatic cleanup** keeps the configured periods for later.

Age-based cleanup skips held accounts, pending operations, unresolved outcomes and records needed for file undo. It retains membership information for active monitors. It does not change recovery points, repository contents, system logs or copies of data in older vaults. Refresh the recovery vault after saving. A replacement host imports enabled cleanup rules paused for review. If the private settings file `/etc/thebackup/activity-retention` is unreadable, cleanup stops and the backup queue stays available.

### Backup monitoring

In WHM, open **Backup monitoring** in the default backup’s **Settings** or in the editor for an individual or shared job. Set each threshold in minutes, hours or days. Zero turns off that alert. The maximum is 366 days.

| Setting | What starts the clock |
| --- | --- |
| No clone for | The last verified destination handoff for this account and job revision. A backup or failed transfer cannot reset it. |
| No backup for | The most recent usable primary recovery point from this job. For a job with no matching point, the clock starts when you enable the rule. |
| Running for | The start of the current attempt, including its backup hooks, replication and retention. |
| Waiting for | Entry into the queue, including time paused. For retries, waiting starts when the retry becomes eligible. |
| Stop attempt after | The start of each backup attempt. The default limit is 12 hours. Set a longer limit explicitly if you want an alert after a day or more. |

A runtime alert must come before the time limit. Crossing an alert threshold leaves the operation running. The time limit can interrupt an attempt. Check **Activity** and the recovery points before starting another run.

**Activity → Whole server → Backup monitoring** lists monitored jobs, critical alerts and the last 100 cleared alerts. Search by account or job name. Shared jobs use the membership from their latest run and track each member separately. A job that has never run can still become overdue. Paused definitions and accounts on recovery hold are excluded. Changing a rule or removing a job can clear an alert without a new backup.

Monitoring uses the local catalogue. A failed attempt, a different job or a missing archive payload cannot clear a missing-backup alert. A partial selection counts for its own job. A primary recovery point can exist even if a later copy fails. Check secondary storage separately.

**Monitor delivery** starts in WHM-only mode. An administrator can set one server-wide email address for critical alerts. Email contains counts only. **Email on new alerts** reports each new incident once. **Daily email summary** reports open and recently cleared alerts at the selected UTC hour and skips empty messages. A quiet day still consumes its scheduled check. The monitor normally checks every 15 seconds and also reacts to job updates.

An accepted handoff means the local mail service accepted the message. It does not confirm delivery to the mailbox. Failed handoffs retry after five minutes while alerts are pending. A restart during an uncertain handoff leaves the result unconfirmed to avoid sending a duplicate. If history or settings cannot be read, delivery pauses while backups continue. Check the private files `/etc/thebackup/monitor-delivery` and `/var/lib/thebackup/monitor-state` before restarting the service.

### Automation hooks

A hook runs a local program before or after a matching operation. Only WHM administrators can configure hooks or see their results. The feature starts with no programs and no registrations.

1. On a disposable Linux host, create a locked system user and primary group named `thebackup-hooks`. Use a non-login shell, no supplementary groups and no access to repository keys, customer homes or privileged commands. Keep this identity separate from hosting accounts.
2. As root, install the programs you trust in `/usr/local/libexec/thebackup-hooks`. Use root-owned directories with no group or world write access. For each program, use a root-owned regular file with group `thebackup-hooks` and mode `0750`. The service rejects links, set-ID files, file capabilities, unsafe permissions and files larger than 16 MiB. A script needs a working interpreter line. Keep its interpreter and dependencies under administrator control.
3. Open **Activity → Whole server → Automation hooks → Add hook** or use **Settings → Automation hooks**. Choose a program and compare its SHA-256 digest with your trusted copy. Choose the operation, when to run it and which details the program needs. Use **per account** for an individual account or directory, or **whole job** for a shared backup or clone. Choose **Enable this hook** when ready. Save without selecting it to keep a disabled registration.
4. Review the latest result in **Automation hooks**. Open **Settings → Backup jobs → Run history** for a shared run or **Activity** for an account attempt. If the program or service identity changes, verify the replacement and save the hook again. Removing a registration leaves the program on disk.

The server allows 32 hooks. Within each phase, hooks run in registration order. Each program has a timeout of 1 to 120 seconds. Choose the scope according to what the program does.

| Scope | When it runs |
| --- | --- |
| Per account | Once per matching attempt, including a fresh capture retry. Copying an existing point again does not repeat capture hooks. Existing registrations keep this behaviour. |
| Whole job | Once before the first account or after all queued accounts finish, including retries and account hooks. A run with no eligible work skips these hooks. |

A failed whole-job check stops all waiting accounts in that run. Changing a required check before the accounts start also stops the run. Whole-job hooks use one worker slot and run one at a time across the server. An after-hook can still finish while new starts are paused.

The server records each scheduled slot before adding accounts to the queue. If the service stops while adding accounts or running a before-hook, it cancels any waiting work for that interrupted run on restart. Check **Run history** before starting a replacement. A completed check stays recorded. An interrupted after-hook leaves the backup or clone result intact. The local history in `/var/lib/thebackup/shared-runs` stays outside the recovery vault.

- **Before** runs before the operation. A nonzero exit, timeout or failed program check stops that attempt and skips remaining before-hooks.
- **After** receives the operation result, including a failed or cancelled attempt. A failed before-hook sets `Blocked`. An after-hook failure appears separately and preserves the operation result, including any verified download or undo. Interrupted hooks are never replayed on startup. Design the program to tolerate interruption.
- **Events** cover backups, account clones, restores and undo, download preparation, catalogue refresh, explicit copy sync, integrity checks and storage reclamation. The offline `restore-missing` command runs restore hooks after checking the absent account, approval and package. Review its terminal output. File previews and fetching an already prepared download do not run hooks.

Programs receive one JSON object on standard input with `Event`, `When`, `JobID`, `Action`, `Attempt` and `Status`. Account events include `Account`. Select the plan ID option to include `PlanID` and, for shared work, `GroupRun`. Match `GroupRun` to the whole job’s `JobID`. The recovery point ID, UTC times, bytes and file counts are optional.

Whole-job events (`backupJob` and `cloneJob`) include `Scheduled` and `Counts`. They omit account names and point IDs. The optional `Definition` contains the saved job name, components, format and destination types or clone peer label. The optional size reports recorded backup bytes and files or the clone package size. A clone with status `Review` still needs a destination check.

Fields without a value are omitted. The service discards standard output and error. The program can still use the network and files available to its Linux identity. Only install reviewed programs that run in the foreground.

### Two-step verification

TheBackup adds a verification step after the hosting panel signs you in. It starts off. Keep the server clock synchronised. Use an authenticator app that supports six-digit TOTP codes with a 30-second period.

In WHM, open **Security → Set up administrator**. Scan the QR code or choose **Enter the key manually**. Enter the current code, then save the eight single-use recovery codes somewhere private and off the server. Never include a QR image, key, setup code, recovery code or session token in tickets, screenshots or logs.

This first setup protects the administrator and enables optional enrolment for other accounts. It also protects `thebackup ctl` for root. Check any automation that uses this command before you begin. **Security → Server settings** has three modes.

| Mode | Who must verify |
| --- | --- |
| Off | Nobody needs a code for backup access. Previously configured devices stay registered. Re-enabling protection requires administrator verification. |
| Optional | The administrator and every user with a connected device or pending setup. |
| Required | The administrator, all customers and all linked resellers. Users without a device need an administrator-issued setup code. |

To enrol a customer or reseller, verify their identity, then open **Security → Manage users**. Choose the login and **Issue setup code**. Deliver it privately. It can start one setup within ten minutes. An invitation immediately requires verification, even in optional mode. A customer who already has the panel open can select **Security** or refresh the page. A reseller enrols once for all linked accounts. Their customers use separate devices.

Use **Lock** when you finish. The browser keeps the session in page memory. A reload requires verification again. Sessions last 15 minutes by default, configurable from 5 to 60 minutes. The service allows up to eight sessions per login and requires verification within the last five minutes for security changes. Five failed login attempts block further attempts for five minutes. A restart ends sessions and pending setup codes. It preserves device registrations, used-code tracking and the failed-attempt limit.

**Manage users → End all sessions** blocks further access from existing sessions, including active download streams. Data already sent cannot be recalled. A job already admitted to the queue can still finish. Changing server settings invalidates other sessions and outstanding setup codes. Refresh the recovery vault after changing the policy or device registrations.

#### CLI access

For a single interactive request, pass the JSON request on standard input. The prompt reads the authenticator or recovery code from the terminal with echo disabled.

```sh
printf '%s' '{"Action":"list"}' | ./thebackup ctl --verify
```

An automation client can instead pass one fresh code over a private pipe on file descriptor 3 and use `ctl --code-fd 3`. Close the pipe after writing the code. These options verify one ordinary request and return no reusable token. To keep existing root automation working, an administrator can clear **Require verification for the root CLI**. This exception applies only to ordinary root API operations. Security changes still require verification. Customer and reseller requests always follow their panel policy.

For multiple requests, a client can send `mfaUnlock` with `Auth.Code` over standard input, then include the returned `Security.Session` as `Session` on each request. Keep the token in memory and end it with `mfaLock`. A response with status 428 and a `Security` object means verification or setup is required. Privacy notices and restore conditions can still apply afterwards. A browser session cannot be reused by `ctl`.

The service relies on the Linux peer identity. Any process running as the same user shares that identity. Two-step verification makes stolen passwords useless, but it cannot fully protect against a program that already runs as the account. Protect the hosting account itself and never expose an active token to an application. Root can manage the host, access repository keys and run offline recovery commands outside the panel. This verification step cannot protect a compromised server administrator.

#### Lost device or replacement host

Use **Use a recovery code** to sign in, then replace the device. **New recovery codes** invalidates all older codes and signs out other sessions. If a customer has no codes left, verify their identity before issuing a replacement. This disconnects the old device immediately. If they cancel setup or let the code expire, issue another code. In optional mode, the administrator can remove a pending setup requirement.

If the administrator loses both the device and the recovery codes, use a trusted root shell. Wait for running work to finish before stopping the service. In the disposable lab, run the following from `/usr/local/thebackup`.

```sh
systemctl stop thebackup
./thebackup reset-root-mfa --confirm-lost-device
systemctl start thebackup
```

Connect a fresh administrator device in WHM. The reset leaves customer and reseller requirements in place and restores root CLI verification. Device records are encrypted under `/var/lib/thebackup` with a separate root-only key. A vault restore carries the server policy and enrolment requirements to the new host. It leaves out authenticator secrets, session tokens and recovery codes. Set up the administrator again, review root automation and issue new setup codes to affected users after activating their accounts.

### User notices

In WHM, open **Accounts → User notices**. Enter a user agreement, a privacy policy or both. Each field takes up to 6,000 bytes of plain text. Review what users will see before saving. Leave a field blank to hide it. Both notices start off.

When either notice changes, cPanel users and resellers must acknowledge the new version before accessing their accounts or downloading prepared files. Declining leaves access locked. Jobs already accepted can finish. After accepting, choose **Backups → Privacy and terms** to reread the notices and check the acknowledgement time.

The service records one private receipt per Linux user. A reseller’s acknowledgement covers the accounts they manage. It does not acknowledge the notices for their customers. A process running under the same Linux user can also acknowledge them. The receipt cannot prove which person used the account.

For clients using `thebackup ctl`, a response with status 428 and a `Privacy` object requires a separate `acceptPrivacy` request. After review, send the returned `Approval`, set `Agree` to true for a displayed agreement and `AcknowledgePolicy` to true for a displayed policy. Omit the checkbox for any absent notice. Retry the original request after acceptance. A restore may still require its own confirmation.

The recovery vault saves the notices. Receipts stay on the original server, so users must acknowledge the notices again on a replacement host.

### Restore conditions

In WHM, open **Settings → Restore conditions** or **Accounts → Restore conditions**. Only server administrators can add, edit, disable or remove conditions. They apply across the server. With no enabled conditions, restores use their usual confirmation.

Add one statement per checkbox. For example, “I checked the destination and the backup date.” The limit is 24 conditions of up to 1,000 characters each. Text displays literally, including any markup. Clear **Require acceptance before restores and undo** to save a disabled draft.

Administrators, resellers and cPanel users must accept every enabled condition for each restore, including separate copies and undo requests. This does not grant any additional access. Previews and downloads keep their existing permissions. Each review lasts ten minutes and applies to one operator, account and request. Closing the review queues nothing.

When the active terms change, waiting restores with different terms stop with **Conflict**. Review the operation again to submit it under the new terms. A running restore continues. **Activity** records the operator’s role, number of conditions accepted and version. Compare the version with **Restore conditions** in WHM. History does not keep the text of old versions.

Clients using `thebackup ctl` receive HTTP 428 and a JSON review on standard output when acceptance is required. After reviewing the text, resubmit the same request with an `Acceptance` object containing the returned `Ticket` and an `Accepted` array of every item ID in display order. A ticket expires on service restart or after use. The service keeps up to 16 pending reviews per operator and account. A process running as the same Linux user can also submit requests. Acceptance records the account’s action, without verifying who was at the keyboard.

### Restore files to their original locations

Choose **Restore → Prepare preview**, then open **Activity → Review changes**. The preview lists missing files, differences, unchanged paths and skipped items. A preview lasts 30 minutes. By default, the service adds missing files and folders. Select **Replace existing files that differ** to replace reviewed versions too. It leaves files found only in the current account in place.

WHM administrators can enable original-location recovery for the account in **Settings**. This gives applications running as that user permission to change files through the service. A reseller's copy permission does not include that access.

The service runs file operations as the account user and checks the contents again before exchanging files. It skips links, hard-linked files and special entries. If another process edits a target, prepare a new preview. Each file exchange is atomic. The service attempts to roll back earlier exchanges if a later one fails. A crash or cancellation can leave some changes applied.

**Undo restore** in **Activity** checks the affected files and returns previous versions. It moves files added by the restore into the private recovery folder and leaves new directories in place. Undo is available for up to 30 days while the job remains in Activity. The hidden `.thebackup-undo-…` folder in the account's home uses disk space and stays there after the undo window. Keep it intact until you no longer need its contents. This operation requires a filesystem that supports atomic exchanges on the same volume.

### Mailbox settings

Select **Mailbox settings** in a WHM job to capture email addresses, quotas, sign-in restrictions, delivery restrictions and outgoing mail holds. Select **Email messages** as well to save the contents. A settings-only backup contains no passwords, password hashes or messages. Full backups can still contain native cPanel credential files.

TheBackup checks cPanel’s [mailbox inventory](https://api.docs.cpanel.net/openapi/cpanel/operation/list_pops_with_disk/) and stops a settings-only job if it cannot verify the list. A full account job can still save the native package. **Backups → Mailbox settings** is available only with a verified settings index.

1. Find the address. Compare the saved quota and access settings with the live mailbox. Search covers all addresses in the backup, including those on later pages. The panel loads 50 comparisons at a time.
2. For a missing address, choose **Review creation**. Check the restrictions below before choosing **Recreate mailbox**. If incoming mail is allowed, deliveries can start immediately. TheBackup asks cPanel to [create the address](https://api.docs.cpanel.net/openapi/cpanel/operation/add_pop/) without sending a welcome email and discards the random initial password. Set a new password in **cPanel → Email Accounts**. cPanel’s self-service Reset Password feature does not support addresses created through this API.
3. If the backup includes messages, select **Activity → Recover messages**, then **Choose messages** when the preview is ready. Merge missing mail to keep new deliveries.
4. For an existing address, **Review quota → Restore quota** leaves the current password, restrictions, holds and messages in place. The same operator can choose **Activity → Undo quota change** for up to 24 hours. Undo requires the encrypted local record, unchanged settings and enough room for current mail under the previous quota.

A conflicting mail directory or Dovecot login stops creation. TheBackup never deletes a recreated mailbox.

For large inventories, the service keeps up to eight lists of saved settings in memory for 45 seconds. Each list belongs to one operator, account and recovery point. Page requests still check permissions, destination policy and live mailbox settings. Restore requests reopen the encrypted backup. The CLI returns the complete list unless `mailboxReview` includes `"Paged":true`. Use `Search` to filter by address and `Cursor` to skip matching rows.

#### Restore mailbox restrictions

In WHM **Settings**, grant mailbox settings access and enable **Allow the account to reapply saved mailbox restrictions**. The second permission starts off. Both permissions also apply to applications running as the account. Self-service requires cPanel’s **Email Accounts** feature. Resellers need their own grants. Message recovery has a separate control.

Choose **Review restrictions** to compare sign-in, incoming mail, outgoing mail and the quota. Applying restrictions to an existing address preserves the password, quota and messages. TheBackup adds saved suspensions and preserves live ones. A live outgoing block or hold takes priority over a different saved rule. A hold affects remote deliveries. TheBackup never releases queued mail. See [cPanel’s mailbox controls](https://docs.cpanel.net/cpanel/email/manage-email-accounts/) and [outgoing holds](https://api.docs.cpanel.net/specifications/cpanel.openapi/email-accounts/email-hold_outgoing).

For a missing address, TheBackup creates the mailbox and then applies each restriction through cPanel. It checks each result against the live mailbox list, Dovecot identity and storage directory. A missing mailbox with conflicting outgoing flags needs manual review. There is no automatic undo for restrictions. Review those changes in **cPanel → Email Accounts**.

#### Recreate an address that rejected incoming mail

cPanel’s [create](https://api.docs.cpanel.net/specifications/cpanel.openapi/email-accounts/email-add_pop) and [suspend incoming mail](https://api.docs.cpanel.net/specifications/cpanel.openapi/email-suspensions/email-suspend_incoming) operations are separate. A temporary Exim rule can defer delivery during the gap. This optional rule requires a WHM administrator. Installation leaves Exim unchanged.

Use a **disposable host** with Exim handling local delivery for the following checks.

1. Back up the lab’s Exim configuration. Create `/var/lib/thebackup-incoming` as a root-owned directory with mode `0711`.
2. In [WHM’s Exim Configuration Manager](https://docs.cpanel.net/whm/service-configuration/exim-configuration-manager/), use **Advanced Editor** to put the packaged `exim-incoming.conf` router before address forwarding and local delivery. Validate the configuration. Check other addresses, aliases and tagged addresses before and after the change. Repeat those checks after an Exim update.
3. Review the missing mailbox. Before creation, TheBackup places a private marker and tests the actual address with `exim -bt`. It requires the specific temporary deferral from its router. The rule covers plus-addresses of that mailbox. A literal `+` in the saved mailbox name requires manual review. A route test cannot verify external delivery paths that bypass this Exim instance.
4. If the operation stops partway through, check the address in cPanel. Reopen the same recovery point and compare the settings again. **Temporary delivery block active** means the marker survived. Apply the remaining restrictions to the existing mailbox. TheBackup verifies the incoming suspension before removing its marker. It leaves an unfamiliar marker untouched.

Keep the router and any pending markers in place until the affected addresses have been checked. The markers belong to this server and are independent of vault imports. Remove the optional router through the Advanced Editor only after all pending recoveries have been resolved.

### Email recovery

Open **Backups → Email**, select an address from the backup and choose **Prepare mailbox**. In **Activity**, select **Choose messages** to restore a whole mailbox, a folder or an individual message. Select a folder before searching by subject or sender. The search shows up to 50 message headers per page. Job history omits subjects, senders and search terms.

A separate recovery folder is the default. Select an active destination mailbox on the same cPanel account. The service checks the cPanel address list and Dovecot’s Linux user mapping. If the original address was removed, you can still copy mail to another active mailbox. The service never sends the messages. Repeating the same copy checks the destination for matching messages. If the folder has changed, inspect it before trying again.

For the original mailbox, **Merge missing messages** adds missing copies without removing new deliveries or replacing existing flags. The check compares Dovecot message identifiers, virtual sizes and folder names. Messages recreated by another system with different identifiers can appear as separate copies.

WHM administrators can enable message recovery for the account in **Settings**. This gives applications running as that account access to the same recovery functions. A reseller’s copy permission does not include them. Original-location file recovery skips the `mail` tree, cPanel’s per-domain password and quota files, password caches and mailbox inventory. Independent home copies and downloads can still contain these sensitive files. Only grant reseller home access to an operator trusted with all home data.

The current adapter targets Dovecot 2.4 and individual Maildir or mdbox mailboxes in `homedir/mail/domain/localpart`. It uses local storage for a protected mailbox archive for 30 minutes and extracts a temporary working copy during inspection and recovery. Allow space for both. The default system mailbox and email filters are outside this workflow. An interrupted import can leave partial results in the destination.

### Email forwarders

In WHM, select **Email forwarders** in a custom job to capture address and domain forwarding rules separately from messages. TheBackup reads the account’s domains and [address](https://api.docs.cpanel.net/openapi/cpanel/operation/list_forwarders/) and [domain](https://api.docs.cpanel.net/openapi/cpanel/operation/list_domain_forwarders/) forwarders through cPanel. The job stops if the inventory is incomplete. A full account job can still save the native package when the mail API is unavailable. Only recovery points with a verified inventory offer **Forwarders**.

1. Open **Backups → Forwarders**. Search by address or domain and select up to 32 missing destinations. Existing recipients stay in place. If another domain destination is active, review it in cPanel before making changes.
2. Choose **Review changes**. Check who will receive future mail, especially for domain-wide rules and destinations outside the account. The service blocks known local forwarding loops. This screen skips catch-alls, pipes, system users, discard and bounce instructions. Use **Mail rules** for default addresses.
3. Choose **Add forwarders** and check **Activity**. Each change is a separate cPanel operation. Avoid editing forwarders elsewhere during recovery. If a change is partial or interrupted, inspect the live routing in cPanel before trying again.

For up to 24 hours, the operator who ran the restore can choose **Activity → Undo forwarding**. Check the recipients before removing the rules. Undo requires the encrypted local record and unchanged routing. It cannot recall messages that have already left the server.

WHM administrators can grant **address forwarders** and **domain forwarders** independently in **Settings**. Both grants also apply to applications running as the account. Self-service requires cPanel’s Forwarder Manager feature. Domain rules also require Email Domain Forwarding. Mailbox recovery alone grants neither permission. Resellers need separate grants for each kind of forwarder.

### Default addresses and email filters

In WHM **Backup jobs**, choose **Default addresses**, **Global email filters** or **Mailbox filters** independently. These selections save routing settings without message bodies. A job that explicitly requests a list fails if cPanel cannot verify it. A full account backup can retain its native package even when the extra list is unavailable.

| Selection | What recovery changes |
| --- | --- |
| Default addresses | Replaces the action for mail sent to an unknown address on a selected domain. You can forward to a verified local mailbox or an external address, use the system inbox, reject the message or discard it silently. A domain forwarder takes priority and blocks replacement. |
| Global email filters | Adds missing filters for incoming mail across this account. |
| Mailbox filters | Adds missing filters to the original mailbox. A missing or suspended mailbox needs attention first. |

Each selection has its own permission in **Settings** and **Reseller access**. All three start off for customers and resellers. Granting access to a cPanel account also grants it to software running as that user. Check cPanel’s email features before granting access.

1. Open **Backups → Mail rules** and choose a list. Search by domain, mailbox, filter name or phrase. Check the current action for each default address. For filters, review the conditions and every destination.
2. Select up to 32 changes. **Review changes** includes your selections even if a search has since hidden them. Confirm replacement, delivery outside this account and any action that can stop delivery as applicable.
3. Choose **Replace defaults** or **Add filters**. Check **Activity** for the verified count. Existing filters keep their order. The service appends selected filters in their saved order and refuses a name collision.
4. To reverse a change, the operator who made it can choose **Undo mail rules** for up to 24 hours while its encrypted record and job remain available. Undo reinstates the previous defaults or removes only the filters that restore added. Verify the proposed actions before confirming. Undo cannot recall or recover messages already delivered or discarded.

Avoid editing mail settings during a restore. The service checks ownership, permissions and current rules again when the job runs. It reads back the affected rules after every write. If cPanel refuses a later change, you can undo the verified changes. If a write is unconfirmed or interrupted, inspect the live configuration before trying again. A new review is required after undo.

The recovery list supports enabled filters with literal header, body and spam-score conditions. Supported actions include delivery, rejection, stopping processing and discarding to `/dev/null`. Rule names, values and recipients must pass validation. Disabled filters, regular expressions, pipes, arbitrary file writes and unsupported actions require manual review. A global filter cannot redirect mail back into the same account. A local mailbox redirect requires an active recipient without forwarding or its own filters. The service cannot check forwarding chains on other servers.

### MySQL and MariaDB recovery

Open **Backups → MySQL** to download an SQL dump or restore a copy. The service creates a new database in the hosting account, imports with a temporary login limited to that database and checks the resulting base table count. **Activity** shows the new database name. Review the data in phpMyAdmin before changing an application's connection settings. An interrupted or failed recovery may leave an incomplete database. The service never drops it automatically.

WHM administrators have access by default. To enable self-service, choose **Settings → Allow the account to download and restore MySQL backups**. This gives local processes running under the account access to its database dumps. A reseller's home-directory grant does not include database access.

The importer supports plain and gzip-compressed SQL files in the package's `mysql` directory and a local MySQL or MariaDB Unix socket. It requires a free database slot and a free database user slot. Dumps that require global privileges, another schema or a privileged definer may fail. Check the activity result and application data before relying on a copy.

### PostgreSQL recovery

Choose **Backups → PostgreSQL** and select **Download** or **Restore a copy**. For self-service, enable **Settings → Allow the account to download and restore PostgreSQL backups** in WHM. This permission is independent of MySQL access. It extends to programs running as the account. Resellers do not inherit it.

The recovery worker reads PostgreSQL tar archives, including gzip-compressed archives, from the package’s `psql` or `pgsql` directory. It asks cPanel to create a new database, confirms ownership and runs `pg_restore` as the account’s Unix user in a single transaction. It skips ownership and privilege statements. Check the new name and table count in **Activity** and verify your data before switching applications.

The server needs local `psql` and `pg_restore` tools, a free database slot and a restricted PostgreSQL login matching the account. The login must work without a password prompt through the local PostgreSQL socket on port 5432. Recovery stops if it cannot confirm ownership or detects elevated role privileges. An archive with no user tables fails verification. A failed operation may leave a new database for inspection. TheBackup never drops it automatically.

### Replace a live database or undo a replacement

**MySQL and MariaDB** can stay in use. One statement moves every table, so a query sees either the current data or the backup. It waits up to three seconds for running queries, which can hold up the website for that long, and tries four times. If a long query keeps a table busy, nothing changes. Use maintenance mode if you cannot afford to lose an order placed at that moment.

**PostgreSQL** needs a maintenance window. TheBackup checks for open connections but cannot stop applications, scheduled jobs or other operators from writing. Pause all writers, close database connections and keep them paused through verification.

If you only need to inspect a backup, use **Restore a copy**.

1. In WHM **Settings**, allow backup access and replacement for the chosen engine. Replacement starts disabled for customers and resellers. A customer grant also applies to software running as that account. Administrators can perform the recovery without enabling customer access.
2. Open **Recovery points**, choose the database engine and select **Prepare replacement** beside the original database. TheBackup restores into a new database with a generated name and checks both databases. Allow space for both copies and time to read them in full.
3. In **Activity**, choose **Review replacement**. Check the original and restored names, table counts, export sizes and tables present on only one side. The original name always comes from the backup. You cannot enter a different target.
4. Read the risks and accept them, or confirm the pause for PostgreSQL. Administrators and resellers also type the live database name. Select **Replace database**. The service checks ownership, permissions and the prepared copy again when the job runs. The previous data moves to the generated database. Applications keep using the original name.
5. Check the result in **Activity** and verify the data. If the job is interrupted or unconfirmed, inspect both databases. The service will not retry an uncertain switch.

Only the operator who prepared the copy can apply it. After a successful replacement, the same operator can choose **Review undo**. Each action is available for up to 24 hours while its source job remains in Activity. Undo requires the previous data and the permissions to match the verified result. On MySQL and MariaDB, new data on the website does not prevent undo. It moves to the second database. On PostgreSQL, any new write prevents automatic undo. Both databases remain on the account even after the review expires.

The service compares streamed SQL exports and database metadata. For a live MySQL or MariaDB database it uses the internal table numbers instead of the content, because the content keeps changing. It refuses to exchange empty databases or sets above 4,096 tables per database. On PostgreSQL, a change during the short interval between the checks and the switch can leave a result that needs manual verification.

- **MySQL and MariaDB** require a local server, a trusted administrative socket login and a native dump client. The service exchanges InnoDB tables in one rename statement. It checks for MySQL 8 or later or MariaDB 10.6.2 or later, case-sensitive names and ordinary tables. Views, routines, events, triggers, foreign keys and table or column grants prevent replacement. Database privileges stay with each name. The import itself uses the restricted login described above.
- **PostgreSQL** requires local peer access, a `pg_dump` client with `--restrict-key` support, matching database settings and the hosting account as owner. A maintenance connection to `postgres` exchanges database names and reapplies supported database grants in a single transaction. The service refuses unsupported privileges and ownership. Only the account login reads or imports the database contents.

### Database users and grants

WHM administrators can enable user recovery separately for each database engine in **Settings**. This gives applications running as the account the same ability to read usernames and change access. A reseller needs a separate grant. The hosting account must also have the corresponding database feature enabled for self-service.

1. In **Recovery points**, choose **MySQL users** or **PostgreSQL users**. These buttons require a saved user inventory and permission to read it. Search by login or database name.
2. Select **JSON** for one login or **Download all as JSON** for the full inventory. The export contains names and database privileges. It excludes passwords, password hashes and table data. Keep it private.
3. Choose **Review** next to a login. Select the databases that need access. You can also choose an ordinary copy from the same point while the verified restore remains in Activity. Copies prepared for replacement are excluded. An administrator can review copies created by other operators.
4. MySQL and MariaDB keep the current privileges and add any missing saved privileges. Select **Replace current privileges** only if you intend to remove permissions absent from the backup. Check the current and proposed access before confirming.
5. For a missing login, you can create the user without assigning any databases. Set a new password in cPanel before connecting an application. TheBackup discards the generated password. Existing logins keep their current passwords.

PostgreSQL recovery checks direct database privileges through the local PostgreSQL socket. cPanel offers grant-all and revoke-all operations for a database. TheBackup refuses to expand partial access, change an elevated role or reproduce role memberships. It does not restore schema, table or sequence permissions.

For up to 24 hours, the operator who applied the grants can select **Activity → Undo grants**. Check the proposed changes before confirming. The service uses an encrypted record and verifies the current privileges before each write. Undo keeps the login and password. If a change stops partway through, check the affected databases in cPanel. The service does not retry an uncertain create. Avoid renaming or recreating a login while recovery is running. The cPanel inventory identifies logins by name.

### Restore DNS records

Open **Backups → DNS** to compare a zone in the backup with the current cPanel zone. Only domains still on this account appear. If another provider hosts your public DNS, check the domain's authoritative nameservers before making changes. This tool writes to cPanel only.

Choose **Select missing** to select record sets absent from the current zone. Each set includes all values for one name and type. For example, selecting an A record with two addresses restores both together. Review the current and proposed values, including their TTLs. Replacing or removing a current set requires confirmation. Unselected records stay in place.

TheBackup reads [dnszones/DOMAIN.db](https://docs.cpanel.net/knowledge-base/backup/backup-tarball-contents/#dnszones) from the encrypted snapshot. It compares A, AAAA, CAA, CNAME, MX, PTR, SRV and TXT records. It leaves NS, SOA and other record types under server control. The zone file must fit within 2 MiB and 4,096 records. File includes and generated record ranges are disabled.

Before writing, the service checks ownership and compares the zone again. It sends the current SOA serial with the [cPanel update](https://api.docs.cpanel.net/specifications/cpanel.openapi/dns-information/dns-mass_edit_zone) and [reads the zone back](https://api.docs.cpanel.net/specifications/cpanel.openapi/dns-information/dns-parse_zone). A conflict requires a new comparison. If Activity reports a partial result, inspect the zone before trying again. DNS changes never retry automatically.

After a verified restore, the same operator can choose **Activity → Undo DNS restore** for up to 24 hours while the job remains in Activity. Undo requires an unchanged zone and the original private recovery data on this server. It restores the previous record values. The SOA serial advances again.

WHM administrators have access by default. **Settings → Allow the account to restore DNS records** gives that account and its applications permission to change website and email routing. The reseller's file access does not include DNS recovery.

### Restore cron jobs

Open **Backups → Cron jobs**. Choose **Show commands** only when you can review the output privately. Scheduled commands and environment settings can contain credentials.

- **Download backup** saves the archived table as a text file. It leaves the installed schedule untouched.
- Use **Select missing** to add jobs without removing current ones. The comparison skips duplicates and flags commands that already run at another time. Selecting a second schedule leaves both in effect.
- Use **Compare full tables** to review a replacement. This restores all jobs, comments and settings together. Jobs absent from the backup stop running. A job that needs a different sequence of environment assignments requires this option.

Check each command and the account name before confirming. Restored commands can run as soon as their schedules allow. **Avoid editing this account's cron table during recovery.** TheBackup checks for changes immediately before calling `crontab` and reads the result back. A separate editor can still write between those steps. If Activity reports a partial or interrupted operation, inspect the current schedule before trying again.

The same operator can choose **Activity → Undo cron restore** for up to 24 hours while the job remains in Activity. Undo checks the installed table before restoring the encrypted local copy. It cannot reverse work a command has already done.

WHM administrators can enable **Settings → Allow the account to restore cron jobs**. This gives applications running as that account the same access. Self-service also requires the cPanel Cron Jobs feature and permission under the system cron access rules. Resellers do not inherit this permission.

The adapter expects a regular `cron/USERNAME` file in the [account package](https://docs.cpanel.net/knowledge-base/backup/backup-tarball-contents/#cron). cPanel documents the directory but leaves the filename unspecified. Verify that path and the `cron` feature check on a licensed lab host. A missing file never clears the live table. The current limits are 1 MiB per table, 2,000 jobs and 8,192 bytes per line. Use a UTF-8 table with a final newline.

### Restore a website certificate

Open **Backups → SSL** and choose a website on the account. Compare the saved certificate with the current one. Check the names, expiry date and SHA-256 fingerprint under **Certificate details**. Two certificates from the same issuer can have the same expiry date. If the current certificate uses AutoSSL, review renewal settings after a replacement.

TheBackup looks for PEM files in the [cPanel account package](https://docs.cpanel.net/knowledge-base/backup/backup-tarball-contents/#apache_tls), including `apache_tls`, `sslcerts`, `sslkeys`, `ssl` and `homedir/ssl`. The SSL review shows public certificate details only. To qualify, a certificate must have a matching key, cover the required website names and chain to a root trusted by the server. An archived root cannot grant trust. The adapter supports RSA keys from 2,048 to 8,192 bits and ECDSA P-256 and P-384. It skips linked files and files over 512 KiB, and limits each directory dump to 32 MiB and each review to 2,048 PEM blocks.

WHM administrators can enable **Settings → Allow the account to restore SSL certificates**. Self-service also requires cPanel's SSL installation permission. Processes running as the account get the same access. A reseller's home-directory grant does not include certificate installation. Review that file grant separately, since a home backup may contain keys.

The worker checks ownership and the [installed certificate](https://api.docs.cpanel.net/specifications/cpanel.openapi/cpanel-account-ssl-management/ssl-installed_hosts) again before [installation](https://api.docs.cpanel.net/specifications/cpanel.openapi/ssl-certificate-management/ssl-install_ssl). Avoid changing the same website through another tool during a restore. The worker verifies the fingerprint over HTTPS on port 443 at the local address reported by cPanel. It checks each website name with SNI. A proxy, separate mail service or CDN can present a different certificate. Verify public endpoints separately.

**Partial** means the worker could not confirm the entire result. Check cPanel and the actual HTTPS listener before taking further action. The service never automatically repeats an SSL installation. If the previous certificate passed verification, the same operator can choose **Activity → Undo SSL restore** for up to 24 hours while the job remains in history. Undo needs the previous public chain, a still-valid certificate, the original key in cPanel and an unchanged website. A first installation has no previous certificate to restore.

### Restore FTP access

Open **Backups → FTP accounts** and search by login or folder. Choose **Review** to compare directories and quotas. Restore files separately before granting access to the folder. TheBackup checks that the directory is inside the current account's home, belongs to that account and contains no symlink in its path. It refuses the home directory itself, hidden directories, and the account's `mail`, `etc` and `ssl` trees.

- For a missing login, the default is to [create the FTP account](https://api.docs.cpanel.net/specifications/cpanel.openapi/ftp-accounts/ftp-add_ftp) with a random password that TheBackup discards. Set a new password in **cPanel → FTP Accounts**. Choose **Reuse the password from this backup** only if everyone who knows it should regain access. This option requires an unchanged account identity and an unambiguous, compatible entry in the protected [proftpdpasswd file](https://docs.cpanel.net/knowledge-base/backup/backup-tarball-contents/#proftpdpasswd).
- For an existing login, recovery changes the directory or quota and keeps the current password. The same operator can choose **Activity → Undo FTP settings** for up to 24 hours while the job remains in history. Undo requires unchanged settings and directories. To remove a recreated login, use cPanel and choose whether to retain the files.

The worker checks ownership and [FTP account settings](https://api.docs.cpanel.net/specifications/cpanel.openapi/ftp-accounts/ftp-list_ftp_with_disk) again before applying the change and reads the result back. Avoid editing the login elsewhere during recovery. The directory and quota are separate cPanel operations. If Activity reports **Partial**, check the login, directory and quota before trying again. The service never automatically repeats an FTP change.

WHM administrators can enable **Settings → Allow the account to restore FTP accounts**. Self-service also requires cPanel's FTP Accounts feature. This grant applies to processes running as the account. Resellers do not inherit it. Primary, anonymous and log-access accounts stay under cPanel control.

The FTP action appears on snapshots with a verified subaccount inventory. A full account capture can still complete when the FTP API is unavailable. A job that explicitly selects FTP requires the inventory. Older packages without it cannot restore individual logins. ProFTPD does not support per-user quotas in cPanel. TheBackup blocks restores when quota support differs or a quota cannot be confirmed.

## Build and test

Use Go 1.26.12 or newer, Bash, Perl, Node.js for the JavaScript syntax check, and restic 0.20.0. The panel assets are embedded. Building requires no npm packages.

```sh
go vet ./...
node --check panel/app.js
node --check panel/archives.js
node --check panel/plans.js
node --check panel/groups.js
node --check panel/clone.js
node --check panel/database-rules.js
node --check panel/database-switch.js
node --check panel/database-users.js
node --check panel/reseller.js
node --check panel/account-history.js
node --check panel/orphan.js
node --check panel/deleted.js
node --check panel/reassignment.js
node --check panel/account-recovery.js
node --check panel/recovery.js
node --check panel/queue.js
node --check panel/activity.js
node --check panel/hooks.js
node --check panel/monitor.js
node --check panel/conditions.js
node --check panel/security.js
node --check panel/storage.js
node --check panel/dns.js
node --check panel/cron.js
node --check panel/ssl.js
node --check panel/ftp.js
node --check panel/forwarders.js
node --check panel/mail-rules.js
node --check panel/mailboxes.js
TEST_RESTIC="$(command -v restic)" go test -race -count=1 -v ./...
bash packaging/build.sh
bash packaging/restic.sh
```

Set `TEST_PERFORMANCE=1` to include the 64 MiB storage test and a 16 MiB comparison of archive size, additional packed bytes and verification time. The comparison uses the same mix of repetitive and random data for each format. Without `TEST_RESTIC`, Go skips repository integration tests. The build writes the complete Linux x86-64 package under `dist/`, including the backup engine and all licences. The second script builds that engine, [restic 0.20.0](https://github.com/restic/restic/releases/tag/v0.20.0) with Go 1.27.5 and security updates to the SFTP, networking and crypto dependencies. It writes `dist/restic-linux-amd64`, and the package build accepts only that exact file. `packaging/release.sh` publishes a version on GitHub. The upstream release binary has a different digest. Restic and its dependencies retain their own licences.

For the isolated Linux tests, run `bash tests/linux.sh`. Set `TEST_RCLONE` to an absolute path to the Linux amd64 rclone 1.76.1 executable to include the authenticated, loopback-only S3 test. The image build downloads Alpine packages. The test containers run with external networking disabled. They exercise SSH/SFTP over loopback, Linux user IDs, the Unix socket, CGI requests, scoped jobs, account filters, repository recovery and the install scripts. Test doubles stand in for cPanel registration, UAPI, systemd and the account packager.

The two-step verification test runs the service, CGI and CLI with separate Linux identities. It checks enrolment, login-code replay, concurrent recovery-code use, restart, sign-out, privileged reset, protected downloads, CLI exceptions and fresh setup after vault import.

`tests/deleted.sh` deletes synthetic accounts and moves their clock instead of the system time. It checks that nothing goes without a rule, without a delivered email or before seven more days, that an offline copy stops the whole removal, that a removal continues after the service was killed, and that protected backups, returning accounts and neighbours keep theirs.

The orphan retention tests create fresh encrypted repositories, backdate synthetic backups and check that expiry leaves the replacement customer and neighbouring account unchanged. They exercise local and loopback SFTP repositories, read-only and disabled destinations, protected copies, archive pairs, unrelated snapshots, incomplete account removal, a returning home directory, metadata changes during a check and service interruption. The current customer browses and exports files during a stalled check on a previous history. A simulated primary failure after secondary cleanup requires a fresh review.

The activity test backdates synthetic records in an isolated container. It checks preview counts, stale approvals, paused and automatic cleanup, role isolation, retained monitor membership and file recovery. It also compares the encrypted repository before and after cleanup. The replacement-host drill checks that history cleanup stays paused and a timed protection survives a rebuild. With `TEST_PERFORMANCE=1` the Go suite measures the recent-jobs list and cleanup preview for 100,000 activity records across 1,000 accounts.

The monitoring test holds a synthetic backup in the packager for at least a minute, queues a second job and lets a third become overdue. It captures mail locally, checks the counts and restarts the service before clearing the last alert. With `TEST_PERFORMANCE=1` the Go tests also time 1,000 monitors over 100,000 catalogue entries.

The hook tests run real programs under the dedicated unprivileged user. They cover permissions, program replacement, failures, timeouts, cancellation, retry attempts, shared jobs and downloads after a failed notification. The shared-job test interrupts the service during both hook phases and checks that it never repeats a running program. The clone test checks the order of whole-job and account events across two hosts. The two-host drill checks that imported hooks stay disabled. Linked schedule tests cover manual runs, circular links, immediate chains, failed notifications, delayed starts across restarts, disabled jobs and a scheduled transfer to a second host.

The privacy test checks isolated acknowledgements, stale reviews, startup permissions and previously prepared downloads. It also checks that a blocked browser download opens the acknowledgement screen without returning account data.

The reseller test changes permissions during export, cancels waiting work, reassigns an account, reuses an owner name and checks that old downloads and reviews stay unavailable. The MariaDB test verifies a reseller restore with downloads disabled. The two-host drill checks that a rebind keeps server restrictions and removes the former owner’s access.

The conditions test runs local restores as separate Linux users. It checks stale decisions, restarts, reseller isolation, in-place recovery and undo. The two-host recovery drill verifies that a replacement server enforces the recovered conditions as soon as the account is active.

The mail tests run Dovecot locally with synthetic messages and no network listeners. The large inventory test times complete panel requests for 10,000 synthetic addresses. It takes the backup engine offline to check that an open preview cannot authorise a write. The restricted mailbox test uses Exim routing checks, exercises a lost response and a restart, and checks that neighbouring addresses still route normally. The cPanel API adapter simulates suspension and outgoing hold settings. They recreate an address in both Maildir and mdbox, recover messages, check quota changes and undo through Dovecot’s quota plugin, and verify that another account’s mail stays intact. A licensed lab still needs to confirm cPanel’s inventory fields, plan limits, feature grants, Dovecot user mapping, welcome email suppression, actual login restrictions, queue holds and routing with the server’s own Exim configuration.

The mail exclusion test checks both recovered files and a gzip archive for unwanted message bodies. It verifies subscriptions, retained flags and nested folders, and checks that an unsafe link prevents publication. Run `bash tests/mail-scale.sh` for a larger test on Docker’s native architecture. It measures capture time, logical snapshot size and restore time, then compares the full content of 4,008 retained messages across Maildir and mdbox. The synthetic workload has equal numbers of new messages in Sales and Trash. The size reduction depends on the proportion of mail in excluded folders.

The archive tests check extracted contents, SHA-256 digests, download permissions, failed builds, expiry and recovery with a disconnected primary. The two-host drill checks that the rebuilt archive matches the mirror byte for byte. The `restorepkg` test uses a local adapter. A licensed host still needs to confirm the package layout and restored account components.

Run `bash tests/group-scale.sh` to time three membership previews on 1,000 synthetic accounts in an isolated Linux container. The test checks all 100 expected names and verifies the owner of 500 customers. It then links ten jobs to one filter and checks the exact 100 accounts joining and 100 leaving each job. Previews must leave job settings and repositories unchanged.

The forwarding test calls Exim in address-testing mode (`-bt`) to verify routing before restore, after restore and after undo. It sends no messages. A simulated cPanel API reads and changes the same private routing tables. Confirm feature identifiers, UAPI responses, domain ownership and Exim routing on a licensed lab host before release.

The mail rules test uses encrypted snapshots, synthetic cPanel API responses and real Exim address and filter tests (`-bt` and `-bf`). It verifies recipient selection, rule order, existing mailboxes, revoked access, interrupted changes and undo. No mail is sent. It also checks that 99 mailbox inventories use four batched calls.

The DNS test restores a synthetic zone from an encrypted repository. BIND validates the zone files and the test compares their contents after undo. A local adapter simulates cPanel's domain list and DNS functions. Confirm UAPI field formats, multi-record requests and serial handling on a licensed lab host before release.

The cron tests use real Cronie tables and synthetic cPanel accounts. The containers leave the scheduler stopped. Set `TEST_ALMA_CRON=1` when running `tests/linux.sh` to repeat the Alpine checks on AlmaLinux 8.10 with Cronie 1.5.2. The tests cover account isolation, stale reviews, replacement, merge, undo and invalid tables.

The SSL test creates a temporary certificate authority and two nginx sites inside an isolated container. A local adapter simulates cPanel's API. OpenSSL checks the certificates actually served on loopback. A licensed lab still needs to confirm real package paths, API parameter handling, virtual host selection, Apache reloads and interaction with AutoSSL.

The FTP test uses a real ProFTPD server over TLS on loopback. It checks which files a restored login can retrieve, including after an undo. A local adapter simulates the cPanel FTP API.

Run `bash tests/ftp-quota.sh` to test quota enforcement on Docker's native architecture. It verifies the Pure-FTPd source archive against Alpine's published checksum and builds with quotas enabled. The test restores a synthetic login from an encrypted snapshot and uses its directory, credential and quota in Pure-FTPd. A 1 MiB limit must accept a 4 KiB upload and reject a 1,100 KiB upload. A licensed cPanel host still needs to confirm native password-file compatibility, feature grants and how cPanel applies the settings.

The Linux suite runs `tests/clone.sh` with two separate filesystems and an isolated loopback network. It uses real SSH, host key checks and forced commands. Simulated cPanel programs create and refresh a synthetic account. The test interrupts a transfer, verifies encrypted block reuse, replaces a damaged block, compares the resulting file, checks an automatic refresh and refuses account reuse, a conflicting domain, owner changes, revoked access and an unconfirmed earlier restore.

Run `bash tests/databases.sh` for MySQL and MariaDB. It runs real MySQL 8.0 and MariaDB 10.11 engines without network access. The MariaDB queue test uses a stand-in for the WHM API and a synthetic cPanel package. It covers permission revocation, cancellation, service interruption, temporary login cleanup and cross-account isolation.

Run `bash tests/database-users.sh` with the MariaDB 10.11 and MySQL 8.0 images available locally. Each engine runs in a separate container. Only the local database socket connects it to the test client. The tests verify access with real SQL queries, preserve a neighbouring account, handle lost responses and check encrypted undo after a restart. Set `TEST_PERFORMANCE=1` to time a 205-login capture, inventory and grant review on both engines.

Run `bash tests/postgres-run.sh` for PostgreSQL 16. It also checks database-user creation, limited privileges, grant verification and undo. The test uses local peer authentication, real tar dumps and a simulated cPanel API. It checks that filtered recovery points omit other databases, grants and user files, that revoking permission blocks downloads and that a restore preserves both the source and a neighbouring account’s data.

Run the replacement tests separately with `TEST_DATABASE_SWITCH=1 bash tests/database-users.sh` and `TEST_DATABASE_SWITCH=1 bash tests/postgres-run.sh`. They check changed data, active connections, grants, revocation, undo after restart and service loss after a committed switch. The MySQL and MariaDB run also replaces a database and undoes it while a simulated website adds orders, empties a cache table and runs slow queries. Every accepted order must survive. Set `TEST_IMAGES` to `mariadb:10.11` or `mysql:8.0` to run one of them. Add `TEST_PERFORMANCE=1` to time the review, switch and verification with 100,001 live rows.

Set `TEST_PERFORMANCE=1` when running the standard PostgreSQL test to add a million-row table. The test measures two captures separated by a one-row edit, restores the second capture and compares the entire table with an ordered binary export. Times include queue polling. The synthetic rows compress well, so use a representative workload to estimate production capacity.

Set `TEST_VERSITYGW` to the absolute path of a Linux amd64 [Versity Gateway](https://github.com/versity/versitygw) binary to include the Object Lock drill in `bash tests/linux.sh`. The tested build uses v1.12.0. The isolated test gateway enforces version retention on loopback. The test hides current indexes, replaces a configuration, verifies recovery from the earlier versions and checks a protected secondary with an independent key. No hosted account is used.

The storage tests check profile access, local and SFTP volume limits, secondary creation and recovery. With `TEST_RCLONE` enabled, they compare more than 1,000 S3 objects against the files on disk and exclude a larger neighbouring prefix. They check that a full primary stops before account packaging, a blocked secondary preserves the primary, and recovery works at the limit. They replace a synthetic repository with a different one that accepts the same password and check that the original identity is enforced. They also recover a downloadable archive from a read-only secondary while the primary is offline.

The Linux suite exercises WHM account creation from an incremental point and a compressed secondary copy. It checks refusal of partial packages, a returning account, changed conditions, service interruption, a misleading success exit and a failed transfer. The restore adapter extracts a real archive, creates a Linux user and installs the saved files. The test compares their contents and ownership and checks the neighbouring account.

The account scale test times a compressed capture and a restore with the primary offline. It verifies checksums and ownership for 4,096 sample pages and a 64 MiB file of random data. The times include queue polling and a local cPanel adapter. They do not predict hosted transfer speeds.

The history drill in `tests/recovery.sh history` creates three synthetic accounts in succession under one username and Unix ID. It verifies private browsing, CGI downloads, unchanged repository checksums, isolated enrolment, stale approvals and recovery from an earlier secondary on a clean host. The Linux suite also measures the WHM list against 1,000 synthetic accounts and checks that a change between requests is visible.

A separate drill uses two containers. Only the test repositories and a separately mounted vault key survive between hosts. The replacement host rebuilds a lost primary, recreates an account from the read-only mirror and verifies that the new user stays locked out until review. It checks the recovered protections and expiry hold. Neither test runs a licensed cPanel transfer.

## Find your way in the code

Every request arrives in `http.go` and goes through one table in `actions.go`, which lists all actions and who may use them. `actions_test.go` repeats the list for customers, so no action opens to them by accident.

| File | What it holds |
| --- | --- |
| `request.go`, `result.go` | What a page sends and what it gets back |
| `account_actions.go`, `account_status.go` | Actions of one account, and what each caller may see of it |
| `queue.go`, `execution.go`, `fairness.go` | Which job runs next, how it runs, and limits between accounts |
| `errors.go` | Errors that people can act on. Each one carries its own HTTP status |
| `repository.go`, `storage*.go`, `archive.go` | The backup engine, storage places and packages |
| `mail*.go`, `database*.go`, `dns*.go`, `cron*.go`, `ssl*.go`, `ftp*.go`, `forward*.go` | One topic each |
| `panel/`, `packaging/`, `tests/` | The pages, the installer and the Linux test suites |

## Lab setup

Use a fresh, licensed x86-64 cPanel host with Jupiter, systemd and synthetic accounts, and [install](#install) TheBackup there. The installer checks every file of the package, installs under `/usr/local/thebackup`, registers the WHM and Jupiter entries and starts the service. Review any partial installation before retrying.

The installer stops if a plugin file, WHM icon or service path is already occupied. It records the installed files and WHM registration in `/usr/local/thebackup/installed.sha256`. The included `uninstall.sh` checks the manifest before stopping the service. If a file changed, inspect the difference before proceeding. Removal keeps account configuration, keys and repositories. The local coexistence test uses a simulated neighbouring plugin and an independent encrypted repository. TheBackup also runs alongside JetBackup on one licensed host.

Prepare a new, empty repository per account. For SFTP, configure a dedicated SSH alias for root with a restricted key, batch mode and a verified host key. Keep repository paths outside user-writable directories. Never put passwords in a repository URL. In WHM, open **Accounts → Choose accounts**. The built-in local destination uses private server storage. For an additional option, create a root-owned file named `/etc/thebackup/destinations` with mode 0600. A file containing `{"offsite":"sftp:backup-lab:/backups"}` makes **offsite** available in WHM. The service appends the account name and initialises a repository with a separate key. WHM enrolment takes effect immediately.

For command-line enrolment of a synthetic account named `labuser` with the SSH alias `backup-lab`, run the following in the lab.

```sh
cd /usr/local/thebackup
./thebackup enrol labuser sftp:backup-lab:/backups/labuser
systemctl restart thebackup
```

For S3-compatible storage, configure an HTTPS repository prefix and set the appropriate provider variables in the root-owned file `/etc/thebackup/labuser.env` with mode 0600 before enrolment. Use one literal `KEY=value` per line. The adapter accepts `AWS_ACCESS_KEY_ID`, `AWS_SECRET_ACCESS_KEY`, `AWS_SESSION_TOKEN` and `AWS_DEFAULT_REGION`. The same environment applies to that account’s secondary copies. Capacity checks need path-style HTTPS access, the correct region and permission to list that repository prefix in a general-purpose bucket. Checks reject redirects. Only numeric loopback endpoints in the lab may use HTTP. The local protocol test does not verify a hosted provider’s permissions, consistency or object lock.

For an administrator-only directory, use `./thebackup enrol-directory reports /srv/reports sftp:backup-lab:/backups/reports`. Use a trusted tree with a root-owned path. The source must be separate from the repository. The capture stays on one filesystem. Administrators can browse and download the content or run `./thebackup recover reports "$POINT"` to recover it privately.

For command-line setup of a secondary, run `./thebackup add-copy labuser mirror sftp:second-lab:/backups/labuser`. Update the recovery vault and restart the service. In Settings, choose **Sync copies**. Each new backup copies available recovery points before expiry runs. If a copy fails, the primary keeps its history. Each secondary uses its own key. Primary expiry never removes secondary data, so monitor storage separately.

An absolute local directory works for testing. Enrolment creates a new key and initialises a repository. It does not import an existing backup set. Add `--reseller` only if you intend to give the current reseller access. Restarting interrupts active work, so enrol accounts before scheduling jobs.

Keep `/etc/thebackup` and `/var/lib/thebackup` root-owned with mode 0700. Preserve credentials and keys separately from the account data. Never share them in an issue. The service identifies local callers by Linux UID. Without two-step verification, any process running as the enrolled user can use that user's recovery permissions, including hosted applications. Hiding a menu item does not revoke those permissions. Turning the `thebackup` feature off hides the icon and closes the cPanel page, also for team users whose role leaves it out. To end access completely, switch the account off or remove its permissions in WHM.

A capture uses cPanel's `pkgacct --incremental` in a fresh private directory. Plan space for the full source package on every run. Restic deduplicates stored blocks. Preflight checks use the last known size, so allow for growth and the initial capture. Keep extra free space for exports and restores.

Schedules repeat within the selected local day. Short months use the last valid date. A repeated hour runs once. Failure alerts use the local sendmail interface. Leave the address blank to keep email off.

Automatic expiry starts disabled. Once enabled, the next successful backup can remove unprotected recovery points outside the policy. Expiry skips points needed by waiting jobs and unexpired previews. These are local safeguards. For S3 protection, configure Object Lock separately. On a protected primary, automatic expiry keeps points within their lock window and checks them again after later backups. **Reclaim storage** runs a separate repository prune.

## Recovery

Record each repository location, the SSH access needed to reach it, and the recovery password outside the host. Losing a repository key can make all of its backups unreadable.

### Recover an earlier account with the same username

TheBackup checks the cPanel creation time, Unix user and group IDs and home directory. A newly created account can have the same username and Unix ID as a former customer. It starts without access to the former customer’s backup history.

In WHM **Accounts**, filter by **Reused usernames**, **Missing accounts** or **Multiple histories**. Choose **Review** or **Histories**. When you are already viewing an account, choose **Account histories**. Only server administrators can inspect, download or select previous histories.

**Check the customer before assigning any history.** Compare the saved domain, creation date, user ID and repository identifier. Where a history has already been reassigned, WHM also shows its original account. The same username alone cannot establish that the current customer owns the data.

| Situation | What to do |
| --- | --- |
| A new customer has the old username | Choose **Start separate history**, select storage, check the new account and type the username. This creates a repository with a new key. The previous customer’s history stays private. Review schedules, shared job filters and permissions for the new account. |
| You only need to inspect or recover files privately | Choose **Inspect backups** and pick the primary or a named secondary. **Browse** lets you download individual files or folders. **Archive** exports the selected recovery point. These reads leave the active account and its permissions unchanged. Keep downloaded data private. |
| The current hosting account already has an earlier history | Find **Matches current account**. Select that history and verify it before activation. WHM does not offer a second empty repository for an identity it already recognises. |
| You need to restore a missing account | Choose **Select for recovery** beside the correct history. Then follow the missing-account procedure below, starting with the backup source. |
| The original customer returned with a newly created account | Choose **Select for recovery**. Review the current owner and saved permissions. Only use **Bind account and activate** if the current account should receive access to all the selected backups. You can then recover individual components, including from partial backups. |

**Select and hold** sets the previous selection aside and suspends customer access, reseller access, schedules and expiry for that username. The account itself keeps running. Finish or cancel pending work before switching. While on hold, you can select a different history if you chose the wrong one. Resolve any outstanding cPanel transfer first.

Activation checks the repository again. It rebuilds the catalogue without transferring old queue entries, download links or undo permissions. Previously configured jobs can run again on their next schedule. The former reseller grant stays off. Review the saved policy and any alert destination before enabling access. Automatic expiry stays suspended until a separate review.

Previous histories retain their keys, destination settings and named copies. When a history is set aside, its root-only storage environment, if configured, is preserved under `/etc/thebackup/REPOSITORY_ID.env`. The original `USERNAME.env` stays in place for fresh enrolments. Update the recovery vault after each change. Vault import verifies historical keys and keeps previous histories inactive on the replacement server. A history keeps its recovery points until an administrator explicitly approves an expiry schedule or another applicable retention rule removes them.

### Expire backups from a disconnected history

**Orphan retention starts off.** A WHM server administrator can enable it for one disconnected history at a time. Only use it when the former customer no longer needs those backups. Check for an account rename or migration first. Suspending an account leaves it in place.

1. Open **Account histories** and find the saved domain, creation date and history ID. Choose **Retention** beside the disconnected history. If the username has been reused, give the new customer a separate history before reviewing the previous one.
2. Enter 1 to 36,500 days and choose **Preview expiry**. The initial suggestion is 180 days. Age starts when each backup was made. A 200-day-old backup can therefore expire immediately under a 180-day rule, even if you disconnected the account today.
3. Review the primary and every secondary. Expand **Backups due for removal** to check dates, IDs and paired archives. The same backup can have a different snapshot ID on each copy. Each location reports its own count. Deduplication means the file sizes do not predict the space reclaimed.
4. Confirm the former customer and destinations, type the displayed phrase and select **Schedule permanent expiry**. The service can remove the last recovery point. It also prunes unreferenced data in each affected repository. Removed snapshots cannot be restored through TheBackup.

In **Activity → Whole server → Recent jobs → Orphan retention**, review schedules or pause a future run. Pausing the server queue also stops new cleanup runs. An operation that has started can finish. Enabling a paused rule requires a fresh preview and confirmation.

The service checks the saved identity, current cPanel records, recovery holds, repository IDs and complete snapshot lists. It rejects mixed repositories, incomplete archives and disabled, read-only or Object Lock destinations. An absent account must also have no remaining home directory or suspension record. Timed and permanent protections apply to matching copies. The service checks each repository with `restic check --read-data` before removing anything. On a large remote repository this can involve substantial transfer and take hours.

Cleanup works on secondary copies first and verifies each retained catalogue. **Blocked** means a check stopped the run before removal. **Interrupted** or **Check storage** means a previous attempt may have changed one or more copies. Inspect all locations before authorising another run. A service restart never repeats an uncertain removal. The private schedule file `/var/lib/thebackup/orphan-retention` stays on the original host and is excluded from recovery vaults.

This rule covers the reviewed backup snapshots and archives. It leaves keys, historical account records, logs, older vaults and provider-managed object versions in place. It cannot certify erasure of all personal data.

### Reassign several histories in WHM

Choose **Accounts → Reassign histories** as a server administrator. Review up to 64 usernames at a time. Missing or suspended accounts, busy repositories and unresolved account transfers need separate attention.

1. Choose one saved history per username. **Select identity matches** fills empty selections only when one saved identity matches the cPanel record and there is no recorded ownership change or conflicting domain.
2. For a migration, use **Check backup dates** to read each primary repository. **Choose newest backups** fills empty selections only where one eligible history has the latest verified point. It skips ties and incomplete checks. Check the owner yourself. The latest backup could belong to a previous customer.
3. Choose **Review selection** and type the displayed hold confirmation. TheBackup checks the complete selection before changing the first account. It checks each account again at its turn and rechecks the dates for selections made by recency. A hold pauses backup access, schedules and automatic expiry. It leaves the hosted sites running.
4. Review the saved and current identities, customer permissions, reseller access and schedules. Tick each changed owner individually. Choose **Review activation** and type the displayed confirmation. Accounts you leave unchecked stay on hold.

Each activation checks the primary repository and rebuilds its catalogue. A failure on one account leaves successful activations in place. If the connection drops, reopen **Accounts** and check **Recovery on hold** before trying again. An account on hold can enter the review again without switching its selected history. Check each result and update the recovery vault. Expiry stays suspended until you review it separately.

The Linux test uses encrypted repositories for two synthetic customers. It checks an older history, a date-based choice, a stale WHM owner, denied reseller and customer requests, service restarts and a missing primary. It compares the stored files before and after the operation.

### Recreate a missing account in WHM

Use this administrator workflow only in a disposable lab, with a trusted package. A real cPanel transfer can change websites, mail routing, DNS, databases and logins. cPanel calls [restricted restore](https://docs.cpanel.net/whm/scripts/the-restorepkg-script/) experimental and warns that it cannot guarantee archive safety. It can skip components, including addon and parked domains.

1. Open **Accounts**, filter by **Missing accounts** and choose **Review**. Check that nobody renamed or moved the account. Avoid creating or transferring another account with this name during recovery.
2. Select **Start recovery**, type the username and choose **Place on hold**. This suspends scheduled work, customer access to TheBackup and automatic expiry. It removes the former reseller grant. Finish or cancel pending work first. Accounts imported from the vault already start on hold.
3. Choose primary storage or a named secondary, then **Find full backups**. TheBackup checks the repository identity and excludes partial points and incomplete archive pairs. Select a point by date and identifier. If the primary is lost, you can create the account from a secondary, but activation requires a working primary.
4. Choose **Review recovery**, check the source, type the username and select **Queue account recovery**. Accept any provider restore conditions. In **Queue**, you can pause a waiting request or cancel before cPanel takes over. TheBackup runs one account creation at a time.
5. Check the cPanel transfer report for errors and skipped items. **Review required** means the account exists after the command returned. Verify the home files, mail, databases, DNS and access separately. The hold controls TheBackup. It cannot stop cPanel from bringing hosted services online.
6. In **Recovery review**, check the current WHM owner, domain, user ID and home directory. Verify the access listed for the customer and reseller. Confirm the review and type the account name to activate. Automatic expiry stays suspended. Review protection and retention before enabling it.

TheBackup refuses a conflicting Linux or cPanel account, a suspension record or a remaining home at the saved path or `/home/USER`. The worker checks for matching `cp/USER` metadata and a home directory in the archive. It invokes `restorepkg --restricted` with an absolute package path and no overwrite option. If no full package exists, create the account separately in WHM, review ownership before binding its history, then recover the available components individually.

After an interruption, check the transfer in cPanel before retrying. TheBackup never replays account creation on restart. If the outcome is uncertain, it keeps the private staged package until you confirm the previous transfer has stopped and queue a new attempt or activate the account in WHM. For a local account put on hold, the previous activity stays in a root-only file named `before-<hold ID>` in its work directory. The new user does not inherit old download links or undo rights.

### Bring accounts back on a new server

Use this when a server is lost and its backups are in a storage place, such as a Hetzner Storage Box. You need no settings, keys or vault from the old server, unless the backups are encrypted.

1. Install TheBackup on the new server and open **Bring accounts back**. It is on the first screen, and under **More** in **Storage** and **Accounts**.
2. Connect the storage place. Use the same folder as the old server. **More options** changes it.
3. Choose the accounts, and a backup date for each one. An account that already exists on the server cannot be selected and never changes. An encrypted backup asks for its key, which is in a `.key` file under `/etc/thebackup` on the old server.
4. Start. TheBackup checks each backup, creates the account through cPanel’s restricted restore and then activates it. Once every account has started, you can close the window.
5. Check each website, then change its DNS. TheBackup does not change DNS outside this server.

With **Nightly backup from tomorrow**, each account is backed up at 04:00 in your browser’s time zone. New backups continue in the same storage place, which becomes the main one for that account. Add a second copy if you want another. Other schedules, permissions and notes of the old server are not in the backups. They are in its recovery vault.

Automatic deletion stays suspended for every returned account until you review its retention. If cPanel reports a problem, the account stays on recovery hold and TheBackup does not try again by itself. Check the cPanel transfer report first. If the old server is still running, stop its backups before you start, so that two servers do not write to the same place.

Only backups of a whole account can come back this way. Restricted restore can skip some components, so check the cPanel report.

### Save recovery settings

The recovery vault keeps the keys of encrypted backups and the settings of this server. Backups without encryption open without it.

Use a separate local or SFTP repository for the recovery vault. Keep an independent off-site copy of the high-entropy password file. The local file must contain at least 32 bytes, be private to root and live outside `/etc/thebackup`. Keep SSH keys and host verification records separately. Supply repository locations and password file paths through the shell variables shown below. Never put passwords in the repository URL.

```sh
./thebackup vault init "$VAULT_REPO" "$PASSWORD_FILE"
./thebackup vault backup "$VAULT_REPO" "$PASSWORD_FILE"
./thebackup vault schedule "$VAULT_REPO" "$PASSWORD_FILE" 02:30
./thebackup vault status
```

Initialise once. The daily time is UTC. Use `off` instead of a time to link the vault for manual runs only. WHM administrators can then use **Recovery vault** to change the schedule, run a backup and see the last service-run result. Manual CLI backups are visible through `vault points`. The service checks the repository data before marking a new vault snapshot ready.

The vault includes private configuration files, account and secondary keys, repository identities, destination policies, hook registrations, server-wide restore conditions, monitoring thresholds and delivery settings, access settings, schedules, named jobs, account queue policies, retention, alert recipients, notes and protection flags. It leaves out server worker limits, queued work, restore previews, download links, live job history and the vault schedule itself. Keep regular files and directories under `/etc/thebackup` private to root. The vault refuses symlinks and hard links to its own password file. Refresh it after enrolment, key changes and changes to protection rules. Refresh the account catalogue first when upgrading from a build that did not record original snapshot identifiers.

Monitor email delivery starts disabled on the replacement host. Review the saved address in **Activity → Whole server → Backup monitoring → Monitor delivery** before enabling it. Monitor history stays on the original server. Shared jobs resume monitoring when enabled again.

Keep approved hook programs and their dependencies separately. The vault restores hook registrations disabled and does not install executables. Recreate the service user, verify each program and check its scope before enabling it on the new host.

### Recover to a clean host

Use a fresh disposable installation for this procedure. Make the vault and credentials available, then list and inspect a specific recovery point as root.

```sh
./thebackup vault points "$VAULT_REPO" "$PASSWORD_FILE"
./thebackup vault inspect "$VAULT_REPO" "$PASSWORD_FILE" "$CONFIG_POINT"
```

Inspection verifies the restored files against their manifest and reports account readiness. To keep a private copy for manual review, use `./thebackup vault recover "$VAULT_REPO" "$PASSWORD_FILE" "$CONFIG_POINT"`. Older snapshots without a manifest support manual recovery only.

Stop the service on the replacement host before importing. Import requires an empty configuration directory, no configured vault schedule and no existing work directory for the imported accounts. It installs the recognised account configuration, keys, environment files and destination profiles as one generation. Review any extra files through manual recovery.

```sh
./thebackup vault import "$VAULT_REPO" "$PASSWORD_FILE" "$CONFIG_POINT" --confirm-empty-host
./thebackup recovery status
```

All imported accounts start on hold. The root CLI can read backup catalogues and stage data before customers get access.

- Use `./thebackup points labuser` to list primary recovery points and `./thebackup recover labuser "$POINT"` to stage a verified package. The live account stays untouched.
- Use `./thebackup archive labuser "$POINT"` to export the stored archive. For an incremental point, this produces a gzip-compressed tar. Append `--tar` or `--gzip` to select a format. A full account uses `cpmove-labuser.tar` or `cpmove-labuser.tar.gz`. A partial archive uses `partial-labuser` as its base name and cannot recreate an account.
- If the primary is unavailable, use `./thebackup points labuser mirror` and `./thebackup recover labuser "$COPY_POINT" mirror`. Use `./thebackup archive labuser "$COPY_POINT" mirror` for the portable file. Secondary identifiers can differ from primary identifiers.
- To rebuild a lost primary while the account is still on hold, use `./thebackup recovery rebuild labuser mirror --confirm-new-primary`. Allow room for the entire secondary repository under `/var/lib/thebackup/repositories`. The command copies ready recovery points into a fresh local repository, checks the data and compares the snapshot trees and original identifiers before updating the configuration. The old primary stays untouched. The account stays on hold.

After restoring the hosting accounts and checking ownership, start the service and open **Recovery review** in WHM. Confirm each account individually. Check the listed reseller and allowed actions before activation. A changed identity needs an explicit rebind. TheBackup drops stale grants and account exceptions but keeps the server defaults. Activation checks the primary, refreshes the catalogue and resumes future schedules. It never replays jobs from the outage.

For offline activation, run `./thebackup recovery status` with the service stopped and review the current identity. Use the returned approval identifier with `./thebackup recovery activate labuser --confirm-resume "$APPROVAL"`. For a verified change of owner identity, use `--confirm-rebind`. Regenerate the review after a rebuild or any identity change.

Automatic expiry stays suspended after activation. In WHM, review each account’s retention and protected recovery points, especially any changes since the vault backup. Match missing protections to current copies before releasing the hold. Link the vault again on the replacement server and capture its updated configuration.

The experimental `restore-missing` command delegates account creation to cPanel's [restricted restore](https://docs.cpanel.net/whm/scripts/the-restorepkg-script/). It refuses an existing account and requires an explicit creation flag. It always builds the package from the stored files, checks every entry and passes the result to cPanel. It refuses packages with links outside the home folder, hard links, devices or the name of another account. Restricted restore may skip components, including addon domains. Review the cPanel report and verify files, databases, mail, DNS, access and account ownership separately. Do not treat process exit as proof of recovery.

With restore conditions enabled, running `./thebackup restore-missing labuser "$POINT" --confirm-new-account` displays the conditions and exits before staging the account. After reviewing every item, repeat the command with `--accept-conditions "$APPROVAL"` using the displayed `Approval` value. The value is specific to the account, repository, recovery point and terms. Without enabled conditions, the creation flag is sufficient. Staging files for inspection with `recover` and `archive` does not create an account.

The included uninstall script removes the plugin and service. It retains keys, state and repositories.

## Compatibility and release status

The comparison uses WHM/cPanel JetBackup 5.4.3.6 CLI help and the JetBackup 5.4 [backup job](https://docs.jetbackup.com/v5.4/adminpanel/backupJobs.html), [administrator restore](https://docs.jetbackup.com/v5.4/adminpanel/restoreAndDownload.html) and [user restore](https://docs.jetbackup.com/v5.4/userpanel/restoreAndDownload.html) guides. The guides distinguish mailbox structure from content, list database users separately from databases and describe permission-based full account restores and live-data merge. They do not establish how JetBackup handles an individual mailbox’s password, restrictions or quota during recovery.

JetBackup's [orphan account guide](https://docs.jetbackup.com/v5.4/adminpanel/accounts.html) distinguishes backup histories for reused usernames. Its [FAQ](https://docs.jetbackup.com/v5.4/adminpanel/faq.html) describes manual account creation and component recovery when the backup lacks panel configuration. TheBackup keeps one selected repository per username and stores earlier histories separately. It requires a server administrator to select a history and verify the current account before activating it. The [JetBackup reassignment API](https://docs.jetbackup.com/v5.4/api/Accounts/reassignAccount.html) identifies the intended record individually. The [bulk API](https://docs.jetbackup.com/v5.4/api/Accounts/reassignAccountMulti.html) uses the most recent backup to identify the last active owner. TheBackup offers a verified date comparison and a separate review before restoring access. The [WHM retention guide](https://docs.jetbackup.com/v5.4/adminpanel/settings.html) bases orphan expiry on backup creation time. TheBackup requires a separate schedule for each reviewed history. JetBackup’s termination-based erasure period and server-wide automatic selection remain separate compatibility items.

JetBackup’s [clone jobs](https://docs.jetbackup.com/v5.4/adminpanel/cloneJobs.html) and [clone API](https://docs.jetbackup.com/v5.4/api/CloneJobs/manageCloneJob.html) describe live account transfers, component selection, destination defaults, filtering, scheduling and monitoring. JetBackup uses rsync and its own restore tools. TheBackup uses a dedicated receiver, changed blocks over SSH and cPanel’s native restore tools. The [per-account clone hook](https://docs.jetbackup.com/v5.4/adminpanel/Hooks/cloneAccountHook.html) and [whole-job hook](https://docs.jetbackup.com/v5.4/adminpanel/Hooks/cloneHook.html) are separate comparison criteria.

The [backup job guide](https://docs.jetbackup.com/v5.4/adminpanel/backupJobs.html) distinguishes a scheduled completion from **Run Backup Job Now**. The [schedule API](https://docs.jetbackup.com/v5.4/api/Schedules/manageSchedule.html) also lists clone completion. TheBackup uses the same scheduled-only rule for both and requires a successful result before starting the next job. The guide does not establish how all failure cases behave in JetBackup.

The [hook API](https://docs.jetbackup.com/v5.4/api/Hooks/manageHook.html) distinguishes whole-job events from account events for both [backups](https://docs.jetbackup.com/v5.4/adminpanel/Hooks/backupHook.html) and clones. TheBackup uses its own JSON format and a dedicated Linux user. Review program inputs before migrating any automation.

JetBackup’s [account backup options](https://docs.jetbackup.com/v5.4/adminpanel/backupJobs.html) describe email structure and cPanel forwarders. The exact catch-all and filter merge behaviour remains unverified. TheBackup uses cPanel’s [default address list](https://api.docs.cpanel.net/openapi/cpanel/operation/list_default_address/), [default address update](https://api.docs.cpanel.net/openapi/cpanel/operation/set_default_address/), [filter list](https://api.docs.cpanel.net/openapi/cpanel/operation/list_filters/) and [filter creation](https://api.docs.cpanel.net/openapi/cpanel/operation/store_filter/) APIs. The [filter deletion](https://api.docs.cpanel.net/openapi/cpanel/operation/delete_filter/) reference documents a mailbox selector. For global undo, TheBackup requires both a matching account-wide list and a matching individual filter under the account username. A licensed host still needs to confirm that selector.

JetBackup treats databases and users as separate backup items. TheBackup uses cPanel's [MySQL user inventory](https://api.docs.cpanel.net/specifications/cpanel.openapi/user-management/mysql-list_users) and [privilege list](https://api.docs.cpanel.net/specifications/cpanel.openapi/user-management/mysql-get_privileges_on_database). Since [setting privileges](https://api.docs.cpanel.net/specifications/cpanel.openapi/user-management/mysql-set_privileges_on_database) replaces the whole list, the service computes the proposed list before sending it. For PostgreSQL it checks [database membership](https://api.docs.cpanel.net/specifications/cpanel.openapi/postgresql-database-management/postgresql-list_databases) and direct grants before using [grant all](https://api.docs.cpanel.net/specifications/cpanel.openapi/postgresql-user-management/postgresql-grant_all_privileges).

The [access guide](https://docs.jetbackup.com/v5.4/adminpanel/gettingStarted.html) describes reseller access scoped to owned accounts and the additional administrative access a panel can delegate. The [permissions guide](https://docs.jetbackup.com/v5.4/adminpanel/permissions.html) distinguishes server defaults from individual overrides. TheBackup requires an explicit link to the current account owner. The [restore conditions API](https://docs.jetbackup.com/v5.4/api/RestoreConditions/manageRestoreCondition.html) lets providers define statements that users must accept before restoring. The [hooks API](https://docs.jetbackup.com/v5.4/api/Hooks/manageHook.html) covers scripts before or after backup, restore, download, reindex and cloning operations. JetBackup describes [job](https://docs.jetbackup.com/v5.4/adminpanel/Hooks/backupHook.html) and [account](https://docs.jetbackup.com/v5.4/adminpanel/Hooks/backupAccountHook.html) callbacks. TheBackup uses its own JSON format. These are comparison criteria. TheBackup’s current permissions and remaining gaps are listed below.

JetBackup's [MFA configuration](https://docs.jetbackup.com/v5.4/adminpanel/settings.html) documents global enablement, mandatory enrolment and CLI verification. TheBackup uses its own device setup and session format. The CLI exception is limited to root because a hosted application can use the same local API as its account.

JetBackup’s [WHM wizard](https://docs.jetbackup.com/v5.4/adminpanel/immutableBackups.html) recommends a 20% buffer. Its [job API](https://docs.jetbackup.com/v5.4/api/BackupJobs/manageBackupJob.html) specifies at least 50%. TheBackup uses the wizard’s 20% rule for calendar retention and explicit day counts for manual protection. The [S3 guide](https://docs.jetbackup.com/v5.4/adminpanel/Destinations/S3.html) describes renewing locks halfway through their lifetime. TheBackup verifies the requested deadline on each protected run and extends any shorter locks.

The [WHM settings guide](https://docs.jetbackup.com/v5.4/adminpanel/settings.html) lists 30 days for logs and 60 for alerts. The [General API](https://docs.jetbackup.com/v5.4/api/Settings/ManageSettingsGeneral.html) describes zero as disabled and shows 30 and 60 in its example. TheBackup requires an administrator to enable age-based cleanup. The [queue guide](https://docs.jetbackup.com/v5.4/adminpanel/queue.html) describes 12 or 48 hours depending on debug mode. TheBackup makes that window independently configurable. The [manual lock API](https://docs.jetbackup.com/v5.4/api/Backups/manageBackupLock.html) distinguishes a fixed period from indefinite protection.

The [JetBackup privacy settings](https://docs.jetbackup.com/v5.4/api/Settings/manageSettingsPrivacy.html) also describe optional encryption selection and a termination-based erasure period. TheBackup offers encryption for each storage place, off by default. User notices do not trigger account deletion or change retention.

JetBackup’s [job API](https://docs.jetbackup.com/v5.4/api/BackupJobs/manageBackupJob.html) specifies day-based thresholds for missing backups and excessive runtime. Its [monitor settings](https://docs.jetbackup.com/v5.4/adminpanel/backupJobs.html) classify these alerts as critical. TheBackup also supports shorter thresholds and queue wait alerts.

The `manageBackupJob` and `manageAccountFilter` help entries describe OR within a filter row and AND between rows. The [account filter API](https://docs.jetbackup.com/v5.4/api/AccountFilters/accountfilters.html) lists filter types, owners and the number of jobs using each filter. TheBackup supports both job-specific rules and a server-wide library with a preview of membership changes. The `manageBackupJob` and `listBackups` help entries list incremental, archived and compressed structures. TheBackup uses standard tar and gzip archives alongside its own file snapshots. The [destination API](https://docs.jetbackup.com/v5.4/api/Destinations/manageDestination.html) lists disk limits from 0 to 100. The [SSH guide](https://docs.jetbackup.com/v5.4/adminpanel/Destinations/SSHDestination.html) describes a disk usage check before backup. TheBackup also supports a separate per-repository S3 budget. This is an independent implementation. It does not read JetBackup's private storage format.

| Area | Current coverage | Still to verify or implement |
| --- | --- | --- |
| Account backup | Named jobs, selected components, database name and size filters, file rules, mail folder exclusions, multiple schedules, independent retention, optional encryption, directory jobs, tar and gzip archives | Licensed cpmove package and restore compatibility |
| Shared jobs | Saved and inline filters, per-job change previews, job duplication, tags, automatic enrolment, schedule tracking, linked backup and clone jobs with delays and paused recovery | Licensed quota and suspension behaviour, delegated management and encryption-state filters |
| Destinations | WHM profiles, connection limits, local and SFTP capacity checks, S3 object measurements and budgets, Compliance Object Lock, recovery from protected versions, read-only and disabled modes, repository identity checks, secondary setup and recovery | Hosted provider and lifecycle acceptance, provider-specific quotas, additional destination types and delegated permissions |
| Account cloning | Paired SSH receivers, account filters, scheduled and manual runs, component and path exclusions, encrypted block reuse after interruption, guarded refresh, suspension, owner and package overrides, monitoring, per-account and whole-job hooks | Licensed cPanel transfer and refresh, separate database user selection, delegated management and multiple receivers per job |
| Recovery | Home copies, original-path restore and undo, downloads, comparisons, Maildir and mdbox message recovery, guarded mailbox creation, restriction recovery, quota recovery and undo, address and domain forwarders, DNS record recovery, cron merge and replacement, website certificates with HTTPS verification, FTP subaccount recovery, guarded undo, administrator package access, offline staging and queued creation of missing accounts from primary or secondary storage | Licensed account recovery, in-place component restores, licensed mail, database, DNS, cron, SSL and FTP acceptance |
| Previous accounts | Multiple histories per username, separate enrolment, administrator inspection and downloads, individual and bulk reassignment, verified recency selection, historical secondary copies, reviewed per-history orphan expiry, a server-wide rule for deleted accounts with a warning email and vault recovery | Licensed identity and transfer checks |
| Mail rules | Default addresses, global and per-mailbox filter selection, separate grants, order checks, Exim lab tests and guarded undo | Licensed feature keys, delivery behaviour and global deletion selector, additional filter types and disabled rules |
| Databases | MySQL, MariaDB and PostgreSQL copies, reviewed replacement and undo with the previous data retained | Licensed cPanel database mappings and grants, remote servers and additional schema layouts |
| Database users | Separate MySQL, MariaDB and PostgreSQL inventories, login creation, selected grants, restored copies, JSON export and guarded undo | Licensed UAPI behaviour, credential portability, nonstandard role and object permissions |
| Operations | Batch jobs, persistent queue, priorities, worker limits, automatic capture and copy retries, per-job monitoring, queue wait and backup age warnings, immediate and daily email alerts, notes, provider-defined restore conditions, per-account and whole-job hooks, shared run history, recent jobs, timed and indefinite protection, retention and integrity checks | Additional notification providers and advanced permissions |
| Two-step verification | Authenticator setup, server policy, one-use recovery codes, protected CLI and downloads, revocation and replacement-host enrolment | Licensed WHM and cPanel session behaviour, interaction with native panel MFA |
| Privacy | Provider agreements and privacy policies, per-user acknowledgements, fresh approval after changes or server replacement, age-based activity and cleared alert cleanup, optional encryption per storage place, backups removed a chosen time after account termination | Erasure of keys and account records, encryption keys managed by the account user |
| Disaster recovery | Accounts brought back on a new server from their storage place, scheduled encrypted vault, clean-host import, identity review, secondary rebuild and two-host container drill | Licensed host recovery, bare-metal jobs and full server rebuild |
| Reseller access | Explicit owner links, 25 permissions, server defaults, locked denials, account overrides and revocation | Delegated administration, licensed WHM access controls and session tests |
| Panel integration | WHM AppConfig and Jupiter packaging, CGI and local UID tests | Installation, upgrade and removal on a fresh licensed server, panel acceptance |

A stable release requires the missing workflows, measured performance at hosting scale and acceptance on a fresh licensed host. The project is unaffiliated with cPanel, WebPros and JetApps.
