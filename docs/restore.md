# Restore

Bring back files, email, databases and settings of an account.

cPanel checks the features of the hosting plan, also when an administrator restores. If the plan has no zone editor, for example, DNS records can be compared but not restored. Switch the feature on in WHM first.

## Restore files to their original locations

Open a day in **Backups** and choose **Restore → Files → Their original place → Compare with current files**, then open **Activity → Review changes**. The preview lists missing files, differences, unchanged paths and skipped items. A preview lasts 30 minutes. By default, the service adds missing files and folders. That includes missing folders above your selection, with the rights they had in the backup. When FileProtect is on in WHM, new folders of a website go back to the web server’s group, so the site opens again. Select **Replace existing files that differ** to replace reviewed versions too. It leaves files found only in the current account in place.

WHM administrators can enable original-location recovery for the account in **Settings**. This gives applications running as that user permission to change files through the service. A reseller's copy permission does not include that access.

The service runs file operations as the account user and checks the contents again before exchanging files. It skips links, hard-linked files, special entries and files that the account itself may not read. To replace such a file, remove it first and prepare a new preview. If another process edits a target, prepare a new preview. Each file exchange is atomic. The service attempts to roll back earlier exchanges if a later one fails. A crash or cancellation can leave some changes applied.

**Undo restore** in **Activity** checks the affected files and returns previous versions. It moves files added by the restore into the private recovery folder and leaves new directories in place. Undo is available for up to 30 days while the job remains in Activity. The hidden `.thebackup-undo-…` folder in the account's home uses disk space and stays there after the undo window. Keep it intact until you no longer need its contents. This operation requires a filesystem that supports atomic exchanges on the same volume.

## Mailbox settings

Select **Mailbox settings** in a WHM job to capture email addresses, quotas, sign-in restrictions, delivery restrictions and outgoing mail holds. Select **Email messages** as well to save the contents. A settings-only backup contains no passwords, password hashes or messages. Full backups can still contain native cPanel credential files.

Addresses with characters other than letters, digits and `. _ + -` before the @ are left out. TheBackup checks cPanel’s [mailbox inventory](https://api.docs.cpanel.net/openapi/cpanel/operation/list_pops_with_disk/) and stops a settings-only job if it cannot verify the list. A full account job can still save the native package. **Backups → Mailbox settings** is available only with a verified settings index.

1. Find the address. Compare the saved quota and access settings with the live mailbox. Search covers all addresses in the backup, including those on later pages. The panel loads 50 comparisons at a time.
2. For a missing address, choose **Review creation**. Check the restrictions below before choosing **Recreate mailbox**. If incoming mail is allowed, deliveries can start immediately. TheBackup asks cPanel to [create the address](https://api.docs.cpanel.net/openapi/cpanel/operation/add_pop/) without sending a welcome email and discards the random initial password. Set a new password in **cPanel → Email Accounts**. cPanel’s self-service Reset Password feature does not support addresses created through this API.
3. If the backup includes messages, select **Activity → Recover messages**, then **Choose messages** when the preview is ready. Merge missing mail to keep new deliveries.
4. For an existing address, **Review quota → Restore quota** leaves the current password, restrictions, holds and messages in place. The same operator can choose **Activity → Undo quota change** for up to 24 hours. Undo requires the encrypted local record, unchanged settings and enough room for current mail under the previous quota.

A conflicting mail directory or Dovecot login stops creation. TheBackup never deletes a recreated mailbox.

For large inventories, the service keeps up to eight lists of saved settings in memory for 45 seconds. Each list belongs to one operator, account and recovery point. Page requests still check permissions, destination policy and live mailbox settings. Restore requests reopen the encrypted backup. The CLI returns the complete list unless `mailboxReview` includes `"Paged":true`. Use `Search` to filter by address and `Cursor` to skip matching rows.

### Restore mailbox restrictions

In WHM **Settings**, grant mailbox settings access and enable **Allow the account to reapply saved mailbox restrictions**. The second permission starts off. Both permissions also apply to applications running as the account. Self-service requires cPanel’s **Email Accounts** feature. Resellers need their own grants. Message recovery has a separate control.

Choose **Review restrictions** to compare sign-in, incoming mail, outgoing mail and the quota. Applying restrictions to an existing address preserves the password, quota and messages. TheBackup adds saved suspensions and preserves live ones. A live outgoing block or hold takes priority over a different saved rule. A hold affects remote deliveries. TheBackup never releases queued mail. See [cPanel’s mailbox controls](https://docs.cpanel.net/cpanel/email/manage-email-accounts/) and [outgoing holds](https://api.docs.cpanel.net/specifications/cpanel.openapi/email-accounts/email-hold_outgoing).

For a missing address, TheBackup creates the mailbox and then applies each restriction through cPanel. It checks each result against the live mailbox list, Dovecot identity and storage directory. A missing mailbox with conflicting outgoing flags needs manual review. There is no automatic undo for restrictions. Review those changes in **cPanel → Email Accounts**.

### Recreate an address that rejected incoming mail

cPanel’s [create](https://api.docs.cpanel.net/specifications/cpanel.openapi/email-accounts/email-add_pop) and [suspend incoming mail](https://api.docs.cpanel.net/specifications/cpanel.openapi/email-suspensions/email-suspend_incoming) operations are separate. A temporary Exim rule can defer delivery during the gap. This optional rule requires a WHM administrator. Installation leaves Exim unchanged.

Try the following on a test server first. A mistake in the Exim configuration stops mail for everyone.

1. Back up the lab’s Exim configuration. Create `/var/lib/thebackup-incoming` as a root-owned directory with mode `0711`.
2. In [WHM’s Exim Configuration Manager](https://docs.cpanel.net/whm/service-configuration/exim-configuration-manager/), use **Advanced Editor** to put the packaged `exim-incoming.conf` router before address forwarding and local delivery. Validate the configuration. Check other addresses, aliases and tagged addresses before and after the change. Repeat those checks after an Exim update.
3. Review the missing mailbox. Before creation, TheBackup places a private marker and tests the actual address with `exim -bt`. It requires the specific temporary deferral from its router. The rule covers plus-addresses of that mailbox. A literal `+` in the saved mailbox name requires manual review. A route test cannot verify external delivery paths that bypass this Exim instance.
4. If the operation stops partway through, check the address in cPanel. Reopen the same recovery point and compare the settings again. **Temporary delivery block active** means the marker survived. Apply the remaining restrictions to the existing mailbox. TheBackup verifies the incoming suspension before removing its marker. It leaves an unfamiliar marker untouched.

Keep the router and any pending markers in place until the affected addresses have been checked. The markers belong to this server and are independent of vault imports. Remove the optional router through the Advanced Editor only after all pending recoveries have been resolved.

## Email recovery

Open **Backups → Email**, select an address from the backup and choose **Prepare mailbox**. In **Activity**, select **Choose messages** to restore a whole mailbox, a folder or an individual message. Select a folder before searching by subject or sender. The search shows up to 50 message headers per page. Job history omits subjects, senders and search terms.

A separate recovery folder is the default. Select an active destination mailbox on the same cPanel account. The service checks the cPanel address list and Dovecot’s Linux user mapping. If the original address was removed, you can still copy mail to another active mailbox. The service never sends the messages. Repeating the same copy checks the destination for matching messages and adds those that are missing, for example after a copy that stopped in a full mailbox. If the folder holds other messages, inspect it before trying again.

For the original mailbox, **Merge missing messages** adds missing copies without removing new deliveries or replacing existing flags. The check compares Dovecot message identifiers, virtual sizes and folder names. Messages recreated by another system with different identifiers can appear as separate copies.

WHM administrators can enable message recovery for the account in **Settings**. This gives applications running as that account access to the same recovery functions. A reseller’s copy permission does not include them. Original-location file recovery skips the `mail` tree, cPanel’s per-domain password and quota files, password caches and mailbox inventory. Independent home copies and downloads can still contain these sensitive files. Only grant reseller home access to an operator trusted with all home data.

The current adapter targets Dovecot 2.4 and individual Maildir or mdbox mailboxes in `homedir/mail/domain/localpart`. It uses local storage for a protected mailbox archive for 30 minutes and extracts a temporary working copy during inspection and recovery. Allow space for both. The default system mailbox and email filters are outside this workflow. An interrupted import can leave partial results in the destination.

## Email forwarders

In WHM, select **Email forwarders** in a custom job to capture address and domain forwarding rules separately from messages. TheBackup reads the account’s domains and [address](https://api.docs.cpanel.net/openapi/cpanel/operation/list_forwarders/) and [domain](https://api.docs.cpanel.net/openapi/cpanel/operation/list_domain_forwarders/) forwarders through cPanel. The job stops if the inventory is incomplete. A full account job can still save the native package when the mail API is unavailable. Only recovery points with a verified inventory offer **Forwarders**.

1. Open **Backups → Forwarders**. Search by address or domain and select up to 32 missing destinations. Existing recipients stay in place. If another domain destination is active, review it in cPanel before making changes.
2. Choose **Review changes**. Check who will receive future mail, especially for domain-wide rules and destinations outside the account. The service refuses a rule that would close a known local forwarding loop. This screen skips catch-alls, pipes, system users, discard and bounce instructions. Use **Mail rules** for default addresses.
3. Choose **Add forwarders** and check **Activity**. Each change is a separate cPanel operation. Avoid editing forwarders elsewhere during recovery. After each change the service reads the list again, so a lost answer from cPanel does no harm. If a change is partial or interrupted, inspect the live routing in cPanel before trying again.

For up to 24 hours, the operator who ran the restore can choose **Activity → Undo forwarding**. Check the recipients before removing the rules. Undo requires the encrypted local record and unchanged routing. It cannot recall messages that have already left the server.

WHM administrators can grant **address forwarders** and **domain forwarders** independently in **Settings**. Both grants also apply to applications running as the account. Self-service requires cPanel’s Forwarder Manager feature. Domain rules also require Email Domain Forwarding. Mailbox recovery alone grants neither permission. Resellers need separate grants for each kind of forwarder.

## Default addresses and email filters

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

## MySQL and MariaDB recovery

Open **Backups → MySQL** to download an SQL dump or restore a copy. The service creates a new database in the hosting account, imports with a temporary login limited to that database and checks the resulting base table count. **Activity** shows the new database name. Review the data in phpMyAdmin before changing an application's connection settings. An interrupted or failed recovery may leave an incomplete database. The service never drops it automatically.

WHM administrators have access by default. To enable self-service, choose **Settings → Allow the account to download and restore MySQL backups**. This gives local processes running under the account access to its database dumps. A reseller's home-directory grant does not include database access.

The importer supports plain and gzip-compressed SQL files in the package's `mysql` directory and a local MySQL or MariaDB Unix socket. It requires a free database slot and a free database user slot. The temporary login can create tables only. A dump with views, triggers, events, stored programs, another schema or a privileged definer fails, and **Activity** names the reason. Import such a dump in phpMyAdmin. A dump can also stop in the middle, for example at a table that was damaged when the backup was made. **Activity** then says that the copy is incomplete, and you cannot use it for a replacement. The import stops before the disk of the database server is full. Check the activity result and application data before relying on a copy.

## PostgreSQL recovery

Choose **Backups → PostgreSQL** and select **Download** or **Restore a copy**. For self-service, enable **Settings → Allow the account to download and restore PostgreSQL backups** in WHM. This permission is independent of MySQL access. It extends to programs running as the account. Resellers do not inherit it.

The recovery worker reads PostgreSQL tar archives, including gzip-compressed archives, from the package’s `psql` or `pgsql` directory. It asks cPanel to create a new database, confirms ownership and runs `pg_restore` as the account’s Unix user in a single transaction. It skips ownership and privilege statements. Check the new name and table count in **Activity** and verify your data before switching applications.

The server needs local `psql` and `pg_restore` tools, a free database slot and a restricted PostgreSQL login matching the account. The login must work without a password prompt through the local PostgreSQL socket on port 5432. Recovery stops if it cannot confirm ownership or detects elevated role privileges. An archive with no user tables fails verification. An extension that only a superuser may add, such as PostGIS, also stops the restore. A failed operation may leave a new database for inspection. TheBackup never drops it automatically.

## Replace a live database or undo a replacement

**MySQL and MariaDB** can stay in use. One statement moves every table, so a query sees either the current data or the backup. TheBackup first waits up to half a minute for long queries to finish, which the website does not notice. During the change itself visitors can wait up to five seconds for a page, plus the time to move the tables, which is about a second for every hundred tables. If the website is too busy, TheBackup tries again, at most four times with a pause in between. In the worst case visitors wait 20 seconds in total. These limits are the same for MySQL and MariaDB. If a long query still keeps a table busy, nothing changes. Use maintenance mode if you cannot afford to lose an order placed at that moment.

**PostgreSQL** needs a maintenance window. TheBackup checks for open connections but cannot stop applications, scheduled jobs or other operators from writing. Pause all writers, close database connections and keep them paused through verification.

If you only need to inspect a backup, use **Restore a copy**.

1. In WHM **Settings**, allow backup access and replacement for the chosen engine. Replacement starts disabled for customers and resellers. A customer grant also applies to software running as that account. Administrators can perform the recovery without enabling customer access.
2. Open a day in **Backups**, choose the database engine and select **Prepare replacement** beside the original database. TheBackup restores into a new database with a generated name and checks both databases. Allow space for both copies and time to read them in full.
3. In **Activity**, choose **Review replacement**. Check the original and restored names, table counts, export sizes and tables present on only one side. The sizes are missing for a MySQL or MariaDB database that takes too long to read. The original name always comes from the backup. You cannot enter a different target.
4. Read the risks and accept them, or confirm the pause for PostgreSQL. Administrators and resellers also type the live database name. Select **Replace database**. The service checks ownership, permissions and the prepared copy again when the job runs. The previous data moves to the generated database. Applications keep using the original name.
5. Check the result in **Activity** and verify the data. If the job is interrupted or unconfirmed, inspect both databases. The service will not retry an uncertain switch.

Only the operator who prepared the copy can apply it. After a successful replacement, the same operator can choose **Review undo**. Each action is available for up to 24 hours while its source job remains in Activity. Undo requires the previous data and the permissions to match the verified result. On MySQL and MariaDB, new data on the website does not prevent undo. It moves to the second database. On PostgreSQL, any new write prevents automatic undo. Both databases remain on the account even after the review expires.

The service compares streamed SQL exports and database metadata. For a live MySQL or MariaDB database it uses the internal table numbers instead of the content, because the content keeps changing. MyISAM tables have no number, so their creation time takes its place. It refuses to exchange empty databases or sets above 4,096 tables per database. On PostgreSQL, a change during the short interval between the checks and the switch can prevent undo.

- **MySQL and MariaDB** require a local server, a trusted administrative socket login and a native dump client. The service exchanges InnoDB and MyISAM tables in one rename statement. It checks for MySQL 8 or later or MariaDB 10.6.2 or later, case-sensitive names and ordinary tables. Views, routines, events, triggers, foreign keys, other table formats and table or column grants prevent replacement. Database privileges stay with each name. The import itself uses the restricted login described above.
- **MyISAM tables** are common in older shops. MySQL moves them one after the other and cannot take back a move that a crash cut short. The review says so when it applies. MariaDB takes the move back itself, and so does MySQL when all tables use InnoDB. A normal restart of the server lets the move finish.
- **PostgreSQL** requires local peer access, PostgreSQL 10 or later, matching database settings and the hosting account as owner. A maintenance connection to `postgres` exchanges database names and reapplies supported database grants in a single transaction. The service refuses unsupported privileges and ownership. Only the account login reads or imports the database contents.

If a table was already damaged before the replacement, it moves with the others. TheBackup cannot read it afterwards, so it does not offer undo. The other tables of the previous data stay readable in the second database.

### If MySQL crashed during the move

This concerns only databases with MyISAM tables on MySQL. **Activity** then says that the switch could not be verified. No table is deleted. Each one is in the original database or in the second one, and a name such as `tbswap1a2b3c4d12_oc_order` belongs to the current data of the table `oc_order`. Keep the website in maintenance mode while you put the tables back.

1. If the second database still has restored tables, going back is the shorter way. Move every restored table that is already in the original database to the second one, then move the `tbswap` tables back under their own names.
2. If all restored tables are in the original database, only rename the remaining `tbswap` tables inside the second database.

Use `RENAME TABLE first.oc_order TO second.oc_order;` as an administrator of the database server. If MySQL lists a table but cannot find its file, the crash came between two steps. The `.MYD` file, the `.MYI` file or both already have the next name, in one of the two database folders. Move them back to the folder and name that MySQL lists, run `FLUSH TABLES;` and go on.

## Database users and grants

WHM administrators can enable user recovery separately for each database engine in **Settings**. This gives applications running as the account the same ability to read usernames and change access. A reseller needs a separate grant. The hosting account must also have the corresponding database feature enabled for self-service.

1. Open a day in **Backups** and choose **MySQL / MariaDB users** or **PostgreSQL users**. These buttons require a saved user inventory and permission to read it. Search by login or database name.
2. Select **JSON** for one login or **Download all as JSON** for the full inventory. The export contains names and database privileges. It excludes passwords, password hashes and table data. Keep it private.
3. Choose **Review** next to a login. Select the databases that need access. You can also choose an ordinary copy from the same point while the verified restore remains in Activity. Copies prepared for replacement are excluded. An administrator can review copies created by other operators.
4. MySQL and MariaDB keep the current privileges and add any missing saved privileges. Select **Replace current privileges** only if you intend to remove permissions absent from the backup. Check the current and proposed access before confirming.
5. For a missing login, you can create the user without assigning any databases. Set a new password in cPanel before connecting an application. TheBackup discards the generated password. Existing logins keep their current passwords.

PostgreSQL recovery checks direct database privileges through the local PostgreSQL socket. cPanel offers grant-all and revoke-all operations for a database. TheBackup refuses to expand partial access, change an elevated role or reproduce role memberships. It does not restore schema, table or sequence permissions.

For up to 24 hours, the operator who applied the grants can select **Activity → Undo grants**. Check the proposed changes before confirming. The service uses an encrypted record and verifies the current privileges before each write. Undo keeps the login and password. If a change stops partway through, check the affected databases in cPanel. The service does not retry an uncertain create. Avoid renaming or recreating a login while recovery is running. The cPanel inventory identifies logins by name.

## Restore DNS records

Open **Backups → DNS** to compare a zone in the backup with the current cPanel zone. Only domains still on this account appear. If another provider hosts your public DNS, check the domain's authoritative nameservers before making changes. This tool writes to cPanel only.

Choose **Select missing** to select record sets absent from the current zone. Each set includes all values for one name and type. For example, selecting an A record with two addresses restores both together. Review the current and proposed values, including their TTLs. Replacing or removing a current set requires confirmation. Unselected records stay in place.

TheBackup reads [dnszones/DOMAIN.db](https://docs.cpanel.net/knowledge-base/backup/backup-tarball-contents/#dnszones) from the encrypted snapshot. It compares A, AAAA, CAA, CNAME, MX, PTR, SRV and TXT records. It leaves NS, SOA and other record types under server control. A set with a value that cannot be copied exactly, such as text in an old encoding or an unusual name, also stays as it is, and the page says how many there are. The zone file must fit within 2 MiB and 4,096 records. File includes and generated record ranges are disabled.

Before writing, the service checks ownership and compares the zone again. It sends the current SOA serial with the [cPanel update](https://api.docs.cpanel.net/specifications/cpanel.openapi/dns-information/dns-mass_edit_zone) and [reads the zone back](https://api.docs.cpanel.net/specifications/cpanel.openapi/dns-information/dns-parse_zone). A conflict requires a new comparison. If Activity reports a partial result, inspect the zone before trying again. DNS changes never retry automatically.

After a verified restore, the same operator can choose **Activity → Undo DNS restore** for up to 24 hours while the job remains in Activity. Undo requires an unchanged zone and the original private recovery data on this server. It restores the previous record values. The SOA serial advances again.

WHM administrators have access by default. **Settings → Allow the account to restore DNS records** gives that account and its applications permission to change website and email routing. The reseller's file access does not include DNS recovery.

## Restore cron jobs

Open **Backups → Cron jobs**. Choose **Show commands** only when you can review the output privately. Scheduled commands and environment settings can contain credentials.

- **Download backup** saves the archived table as a text file. It leaves the installed schedule untouched.
- Use **Select missing** to add jobs without removing current ones. The comparison skips duplicates and flags commands that already run at another time. Selecting a second schedule leaves both in effect.
- Use **Compare full tables** to review a replacement. This restores all jobs, comments and settings together. Jobs absent from the backup stop running. A job that needs a different sequence of environment assignments requires this option.

An account can only bring back jobs and tables that keep its current shell. When a backup is older than the jail of an account, the administrator has to restore those jobs.

Check each command and the account name before confirming. Restored commands can run as soon as their schedules allow. **Avoid editing this account's cron table during recovery.** TheBackup checks for changes immediately before calling `crontab` and reads the result back. A separate editor can still write between those steps. If Activity reports a partial or interrupted operation, inspect the current schedule before trying again.

The same operator can choose **Activity → Undo cron restore** for up to 24 hours while the job remains in Activity. Undo checks the installed table before restoring the encrypted local copy. It cannot reverse work a command has already done.

WHM administrators can enable **Settings → Allow the account to restore cron jobs**. This gives applications running as that account the same access. Self-service also requires the cPanel Cron Jobs feature and permission under the system cron access rules. Resellers do not inherit this permission.

The adapter expects a regular `cron/USERNAME` file in the [account package](https://docs.cpanel.net/knowledge-base/backup/backup-tarball-contents/#cron). cPanel documents the directory but leaves the filename unspecified. A missing file never clears the live table. The current limits are 1 MiB per table, 2,000 jobs and 8,192 bytes per line. Use a UTF-8 table with a final newline.

## Restore a website certificate

Open **Backups → SSL** and choose a website on the account. Compare the saved certificate with the current one. Check the names, expiry date and SHA-256 fingerprint under **Certificate details**. Two certificates from the same issuer can have the same expiry date. If the current certificate uses AutoSSL, review renewal settings after a replacement.

TheBackup looks for PEM files in the [cPanel account package](https://docs.cpanel.net/knowledge-base/backup/backup-tarball-contents/#apache_tls), including `apache_tls`, `sslcerts`, `sslkeys`, `ssl` and `homedir/ssl`. The SSL review shows public certificate details only. To qualify, a certificate must have a matching key, cover the required website names and chain to a root trusted by the server. An archived root cannot grant trust. The adapter supports RSA keys from 2,048 to 8,192 bits and ECDSA P-256 and P-384. It skips linked files and files over 512 KiB, and limits each directory dump to 32 MiB and each review to 2,048 different certificates and keys.

WHM administrators can enable **Settings → Allow the account to restore SSL certificates**. Self-service also requires cPanel's SSL installation permission. Processes running as the account get the same access. A reseller's home-directory grant does not include certificate installation. Review that file grant separately, since a home backup may contain keys.

The worker checks ownership and the [installed certificate](https://api.docs.cpanel.net/specifications/cpanel.openapi/cpanel-account-ssl-management/ssl-installed_hosts) again before [installation](https://api.docs.cpanel.net/specifications/cpanel.openapi/ssl-certificate-management/ssl-install_ssl). Avoid changing the same website through another tool during a restore. The worker verifies the fingerprint over HTTPS on port 443 at the local address reported by cPanel. Behind NAT it uses the local address that cPanel lists for the public one. It checks each website name with SNI. A proxy, separate mail service or CDN can present a different certificate. Verify public endpoints separately.

**Partial** means the worker could not confirm the entire result. Check cPanel and the actual HTTPS listener before taking further action. The service never automatically repeats an SSL installation. If the previous certificate passed verification, the same operator can choose **Activity → Undo SSL restore** for up to 24 hours while the job remains in history. Undo needs the previous public chain, a still-valid certificate, the original key in cPanel and an unchanged website. A first installation has no previous certificate to restore.

## Restore FTP access

Open **Backups → FTP accounts** and search by login or folder. Choose **Review** to compare directories and quotas. Restore files separately before granting access to the folder. TheBackup checks that the directory is inside the current account's home, belongs to that account and contains no symlink in its path. It refuses the home directory itself, hidden directories, and the account's `mail`, `etc` and `ssl` trees.

- For a missing login, the default is to [create the FTP account](https://api.docs.cpanel.net/specifications/cpanel.openapi/ftp-accounts/ftp-add_ftp) with a random password that TheBackup discards. Set a new password in **cPanel → FTP Accounts**. Choose **Reuse the password from this backup** only if everyone who knows it should regain access. This option requires an unchanged account identity and an unambiguous, compatible entry in the protected [proftpdpasswd file](https://docs.cpanel.net/knowledge-base/backup/backup-tarball-contents/#proftpdpasswd).
- For an existing login, recovery changes the directory or quota and keeps the current password. The same operator can choose **Activity → Undo FTP settings** for up to 24 hours while the job remains in history. Undo requires unchanged settings and directories. To remove a recreated login, use cPanel and choose whether to retain the files.

The worker checks ownership and [FTP account settings](https://api.docs.cpanel.net/specifications/cpanel.openapi/ftp-accounts/ftp-list_ftp_with_disk) again before applying the change and reads the result back. Avoid editing the login elsewhere during recovery. The directory and quota are separate cPanel operations. If Activity reports **Partial**, check the login, directory and quota before trying again. The service never automatically repeats an FTP change.

WHM administrators can enable **Settings → Allow the account to restore FTP accounts**. Self-service also requires cPanel's FTP Accounts feature. This grant applies to processes running as the account. Resellers do not inherit it. Primary, anonymous and log-access accounts stay under cPanel control.

The FTP action appears on snapshots with a verified subaccount inventory. A full account capture can still complete when the FTP API is unavailable. A job that explicitly selects FTP requires the inventory. Older packages without it cannot restore individual logins. ProFTPD does not support per-user quotas in cPanel. TheBackup blocks restores when quota support differs or a quota cannot be confirmed.
