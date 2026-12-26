# Recovery

Record each repository location, the SSH access needed to reach it, and the recovery password outside the host. Losing a repository key can make all of its backups unreadable.

## Recover an earlier account with the same username

TheBackup checks the cPanel creation time, Unix user and group IDs and home directory. A newly created account can have the same username and Unix ID as a former customer. It starts without access to the former customer’s backup history.

In WHM **Accounts**, filter by **Reused usernames**, **Missing accounts** or **Multiple histories**. Choose **Review** for a reused username, or **Histories**. For a missing account, **Histories** is under **More**. When you are already viewing an account, choose **Account histories**. Only server administrators can inspect, download or select previous histories.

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

## Expire backups from a disconnected history

**Orphan retention starts off.** A WHM server administrator can enable it for one disconnected history at a time. Only use it when the former customer no longer needs those backups. Check for an account rename or migration first. Suspending an account leaves it in place.

1. Open **Account histories** and find the saved domain, creation date and history ID. Choose **Retention** beside the disconnected history. If the username has been reused, give the new customer a separate history before reviewing the previous one.
2. Enter 1 to 36,500 days and choose **Preview expiry**. The initial suggestion is 180 days. Age starts when each backup was made. A 200-day-old backup can therefore expire immediately under a 180-day rule, even if you disconnected the account today.
3. Review the primary and every secondary. Expand **Backups due for removal** to check dates, IDs and paired archives. The same backup can have a different snapshot ID on each copy. Each location reports its own count. Deduplication means the file sizes do not predict the space reclaimed.
4. Confirm the former customer and destinations, type the displayed phrase and select **Schedule permanent expiry**. The service can remove the last recovery point. It also prunes unreferenced data in each affected repository. Removed snapshots cannot be restored through TheBackup.

In **Activity → Whole server → More → Orphan retention**, review schedules or pause a future run. Pausing the server queue also stops new cleanup runs. An operation that has started can finish. Enabling a paused rule requires a fresh preview and confirmation.

The service checks the saved identity, current cPanel records, recovery holds, repository IDs and complete snapshot lists. It rejects mixed repositories, incomplete archives and disabled, read-only or Object Lock destinations. An absent account must also have no remaining home directory or suspension record. Timed and permanent protections apply to matching copies. The service checks each repository with `restic check --read-data` before removing anything. On a large remote repository this can involve substantial transfer and take hours.

Cleanup works on secondary copies first and verifies each retained catalogue. **Blocked** means a check stopped the run before removal. **Interrupted** or **Check storage** means a previous attempt may have changed one or more copies. Inspect all locations before authorising another run. A service restart never repeats an uncertain removal. The private schedule file `/var/lib/thebackup/orphan-retention` stays on the original host and is excluded from recovery vaults.

This rule covers the reviewed backup snapshots and archives. It leaves keys, historical account records, logs, older vaults and provider-managed object versions in place. It cannot certify erasure of all personal data.

## Reassign several histories in WHM

Choose **Accounts → Reassign histories** as a server administrator. Review up to 64 usernames at a time. Missing or suspended accounts, busy repositories and unresolved account transfers need separate attention.

1. Choose one saved history per username. **Select identity matches** fills empty selections only when one saved identity matches the cPanel record and there is no recorded ownership change or conflicting domain.
2. For a migration, use **Check backup dates** to read each primary repository. **Choose newest backups** fills empty selections only where one eligible history has the latest verified point. It skips ties and incomplete checks. Check the owner yourself. The latest backup could belong to a previous customer.
3. Choose **Review selection** and type the displayed hold confirmation. TheBackup checks the complete selection before changing the first account. It checks each account again at its turn and rechecks the dates for selections made by recency. A hold pauses backup access, schedules and automatic expiry. It leaves the hosted sites running.
4. Review the saved and current identities, customer permissions, reseller access and schedules. Tick each changed owner individually. Choose **Review activation** and type the displayed confirmation. Accounts you leave unchecked stay on hold.

Each activation checks the primary repository and rebuilds its catalogue. A failure on one account leaves successful activations in place. If the connection drops, reopen **Accounts** and check **Recovery on hold** before trying again. An account on hold can enter the review again without switching its selected history. Check each result and update the recovery vault. Expiry stays suspended until you review it separately.

The Linux test uses encrypted repositories for two synthetic customers. It checks an older history, a date-based choice, a stale WHM owner, denied reseller and customer requests, service restarts and a missing primary. It compares the stored files before and after the operation.

## Recreate a missing account in WHM

Use a package that you trust. A cPanel transfer can change websites, mail routing, DNS, databases and logins. cPanel calls [restricted restore](https://docs.cpanel.net/whm/scripts/the-restorepkg-script/) experimental and warns that it cannot guarantee archive safety. It can skip components, including addon and parked domains.

1. Open **Accounts**, filter by **Missing accounts** and choose **More → Bring account back**, or **Review** when the account is already on hold. Check that nobody renamed or moved the account. Avoid creating or transferring another account with this name during recovery.
2. Select **Start recovery**, type the username and choose **Place on hold**. This suspends scheduled work, customer access to TheBackup and automatic expiry. It removes the former reseller grant. Finish or cancel pending work first. Accounts imported from the vault already start on hold.
3. Choose primary storage or a named secondary, then **Find full backups**. TheBackup checks the repository identity and excludes partial points and incomplete archive pairs. Select a point by date and identifier. If the primary is lost, you can create the account from a secondary, but activation requires a working primary.
4. Choose **Review recovery**, check the source, type the username and select **Queue account recovery**. Accept any provider restore conditions. In **Activity → Whole server**, you can pause a waiting request or cancel before cPanel takes over. TheBackup runs one account creation at a time.
5. Check the cPanel transfer report for errors and skipped items. **Review required** means the account exists after the command returned. Verify the home files, mail, databases, DNS and access separately. The hold controls TheBackup. It cannot stop cPanel from bringing hosted services online.
6. In **Recovery review**, check the current WHM owner, domain, user ID and home directory. Verify the access listed for the customer and reseller. Confirm the review and type the account name to activate. Automatic expiry stays suspended. Review protection and retention before enabling it.

TheBackup refuses a conflicting Linux or cPanel account, a suspension record or a remaining home at the saved path or `/home/USER`. The worker checks for matching `cp/USER` metadata and a home directory in the archive. It invokes `restorepkg --restricted` with an absolute package path and no overwrite option. If no full package exists, create the account separately in WHM, review ownership before binding its history, then recover the available components individually.

After an interruption, check the transfer in cPanel before retrying. TheBackup never replays account creation on restart. If the outcome is uncertain, it keeps the private staged package until you confirm the previous transfer has stopped and queue a new attempt or activate the account in WHM. For a local account put on hold, the previous activity stays in a root-only file named `before-<hold ID>` in its work directory. The new user does not inherit old download links or undo rights.

## Bring accounts back on a new server

Use this when a server is lost and its backups are in a storage place, such as a Hetzner Storage Box. You need no settings, keys or vault from the old server, unless the backups are encrypted.

1. Install TheBackup on the new server and open **Bring accounts back**. It is on the first screen, and under **More** in **Storage** and **Accounts**.
2. Connect the storage place. Use the same folder as the old server. **More options** changes it.
3. Choose the accounts, and a backup date for each one. An account that already exists on the server cannot be selected and never changes. An encrypted backup asks for its key, which is in a `.key` file under `/etc/thebackup` on the old server.
4. Accept the restore conditions if this server has any, then start. TheBackup checks each backup, creates the account through cPanel’s restricted restore and then activates it. Once every account has started, you can close the window.
5. Check each website, then change its DNS. TheBackup does not change DNS outside this server.

With **Nightly backup from tomorrow**, each account is backed up at 04:00 in your browser’s time zone. New backups continue in the same storage place, which becomes the main one for that account. Add a second copy if you want another. Other schedules, permissions and notes of the old server are not in the backups. They are in its recovery vault.

Automatic deletion stays suspended for every returned account until you review its retention. If cPanel reports a problem, the account stays on recovery hold and TheBackup does not try again by itself. Check the cPanel transfer report first. If the service stops before an account is in the queue, start the same account again. It goes on where it stopped. If the old server is still running, stop its backups before you start, so that two servers do not write to the same place.

Only backups of a whole account can come back this way. Restricted restore can skip some components, so check the cPanel report.

## Save recovery settings

The recovery vault keeps the keys of encrypted backups and the settings of this server. Backups without encryption open without it.

Use a separate local or SFTP repository for the recovery vault. Keep an independent off-site copy of the high-entropy password file. The local file must contain at least 32 bytes, be private to root and live outside `/etc/thebackup`. Keep SSH keys and host verification records separately. Supply repository locations and password file paths through the shell variables shown below. Never put passwords in the repository URL.

```sh
./thebackup vault init "$VAULT_REPO" "$PASSWORD_FILE"
./thebackup vault backup "$VAULT_REPO" "$PASSWORD_FILE"
./thebackup vault schedule "$VAULT_REPO" "$PASSWORD_FILE" 02:30
./thebackup vault status
```

Initialise once. The daily time is UTC. Use `off` instead of a time to link the vault for manual runs only. WHM administrators can then use **Recovery vault** to change the schedule, run a backup and see the last service-run result. Manual CLI backups are visible through `vault points`. The service checks the repository data before marking a new vault snapshot ready. If monitor email is on, its address gets one message when the vault stops working and one when it works again. **Recovery vault** always shows a failure, and `journalctl -u thebackup` names the reason.

The vault includes private configuration files, account and secondary keys, repository identities, destination policies, hook registrations, server-wide restore conditions, monitoring thresholds and delivery settings, access settings, schedules, named jobs, account queue policies, retention, alert recipients, notes and protection flags. It leaves out server worker limits, the rules for new and deleted accounts, clone pairings, queued work, restore previews, download links, live job history and the vault schedule itself. Set those again on the new server. Keep regular files and directories under `/etc/thebackup` private to root. The vault refuses symlinks and hard links to its own password file. Refresh it after enrolment, key changes and changes to protection rules. Refresh the account catalogue first when upgrading from a build that did not record original snapshot identifiers.

Monitor email delivery starts disabled on the replacement host. Review the saved address in **Activity → Whole server → Backup monitoring → Monitor delivery** before enabling it. Monitor history stays on the original server. Shared jobs resume monitoring when enabled again.

Keep approved hook programs and their dependencies separately. The vault restores hook registrations disabled and does not install executables. Recreate the service user, verify each program and check its scope before enabling it on the new host.

## When the files of one account are damaged

If the settings, key or job history of an account cannot be read, the service starts without it. All other accounts keep working. **Accounts** marks the account with **Its files cannot be read**, and the service log names the file. Show the log with `journalctl -u thebackup`. If monitor email is on, its address gets one message with the names, and another one only when the list changes.

Nothing touches the account in this state. It cannot be enrolled or switched on again, it gets no new key, and no rule removes its backups. The recovery vault reports a failure instead of saving a copy without the account, and storage places cannot be removed. Repair the file, for example from the recovery vault, and run `systemctl restart thebackup`. The account continues with its backups.

Two accounts that use the same key are different. The service does not start, because each could remove the backups of the other. The log names both.

## Recover to a clean host

Use a fresh installation for this procedure. Make the vault and credentials available, then list and inspect a specific recovery point as root.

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

The `restore-missing` command delegates account creation to cPanel's [restricted restore](https://docs.cpanel.net/whm/scripts/the-restorepkg-script/). It refuses an existing account and requires an explicit creation flag. It always builds the package from the stored files, checks every entry and passes the result to cPanel. It refuses packages with links outside the home folder, hard links, devices or the name of another account. Restricted restore may skip components, including addon domains. Review the cPanel report and verify files, databases, mail, DNS, access and account ownership separately. Do not treat process exit as proof of recovery.

With restore conditions enabled, running `./thebackup restore-missing labuser "$POINT" --confirm-new-account` displays the conditions and exits before staging the account. After reviewing every item, repeat the command with `--accept-conditions "$APPROVAL"` using the displayed `Approval` value. The value is specific to the account, repository, recovery point and terms. Without enabled conditions, the creation flag is sufficient. Staging files for inspection with `recover` and `archive` does not create an account.

The included uninstall script removes the plugin and service. While a backup or restore is running it stops with a message. Add `--now` to interrupt that work. It retains keys, state and repositories.
