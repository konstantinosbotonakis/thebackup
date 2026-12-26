# Clone accounts to a standby server

A clone job reads the current accounts on the source server and creates or updates accounts on another cPanel server over SSH. It runs independently of backup retention. Keep separate recovery points so you can recover older data.

**Keep the standby server isolated.** A restore can start websites, email, DNS and scheduled tasks. Block outside traffic and mail delivery on the standby before the first run. Suspension happens after the restore. Use only a source you trust with root access. cPanel describes [restricted restore](https://docs.cpanel.net/whm/scripts/the-restorepkg-script/) as experimental. It can skip components, including addon domains and aliases, and cannot guarantee that a package is safe.

## Pair two hosts

Pair only servers that you control. A paired source chooses the hosting plan and the owner of the accounts that it creates here.

Install the same TheBackup version on both hosts. A receiver with version 0.1.0 still works, but it refuses accounts with file names in old encodings and gets fewer links. In this example, `east` identifies the source on the receiver, `my-ssh-alias` is the source administrator’s SSH alias for the receiver and `standby` is the name WHM will show.

1. As root on the receiver, run `thebackup clone-allow east --refresh alice`. The usernames after the source label form the complete allowlist. Omit `--refresh` for creation only. Repeating the command replaces that source’s allowlist and refresh permission.
2. Use a dedicated SSH key. On the receiver, prefix the corresponding public key in root’s `authorized_keys` with `restrict,command="/usr/local/thebackup/thebackup clone-receive east"` and a space. Keep the private key on the source. Never grant this key an unrestricted shell.
3. On the source, configure `my-ssh-alias` in root’s OpenSSH configuration with the correct host, port, identity file and `IdentitiesOnly yes`. Verify the receiver’s host key independently and pin it in root’s `known_hosts`. Run `thebackup clone-add standby my-ssh-alias`. The panel only sees the destination label, pairing revision and refresh permission.
4. To stop new transfers, use `thebackup clone-disable standby` on the source or `thebackup clone-deny east` on the receiver. Revoke the dedicated key when retiring a pairing. A transfer already handed to cPanel can still finish. Scheduled jobs for this pairing then end as failed in **Run history** until you edit or pause them.

Pairings, SSH keys and receiver receipts stay on the original hosts. The recovery vault saves the job definitions. After a vault import, establish the pairing again, edit the paused job and review the current accounts before enabling it.

## Create and check a job

1. In WHM **Settings → Backup jobs → New clone job**, select the accounts and choose **Preview accounts**. Shared filters, new account enrolment and schedules work as they do for shared backup jobs. Selecting automatic enrolment also creates a backup repository for each new match.
2. Choose a paired server. Leave refresh off for the first run if you only want to create accounts. A refresh requires permission at both ends. The destination checks the source pairing, account identity, owner and primary domain against its previous receipt. A matching username alone cannot authorize an update. The receiver refuses accounts enrolled in its own TheBackup service.
3. Choose the contents. Panel settings are required. Each database engine includes its users and grants. To copy email settings without messages, leave **Email settings** selected and clear **Email messages**. Cron starts unchecked. Home exclusions accept a relative path, a filename pattern such as `*.log` or a pattern such as `**/cache`. Links that lead outside the home folder and special files are skipped and counted.
4. Set destination owner and package overrides if required. The source server stays in service. Check the schedule before saving because a due job can start immediately. Type the receiving server’s label to enable the job. For a manual run, choose **Review and run**, check the matched accounts and confirm the destination again.
5. Check each account in **Activity**. **Review** means that the receiver found the account and verified its identity and requested settings. Read cPanel’s transfer report on the receiving server. Verify website content, mailbox access, databases, certificates and routing before directing any traffic to it.

Cloning uses a fresh [account package](https://docs.cpanel.net/whm/scripts/the-pkgacct-script/) and sends changed 1 MiB blocks. Both hosts check the archive and its SHA-256 digest. The receiver encrypts cached blocks with AES-256-GCM in `/var/lib/thebackup/clones/USER/blocks` and stores the per-account key separately in the root-only `/var/lib/thebackup/clone-peers/` directory. Both are on the receiving host. A root compromise can expose both. The receiver writes a private, readable cPanel package for the restore, then removes it after confirmation. Use encrypted disks on both hosts. Allow space for packaging, the transfer file and the restored account. An interrupted transfer can reuse complete blocks on the next run. A refresh uses `restorepkg --restricted --skipaccount` and can leave destination-only files in place. There is no automatic traffic switch, reverse synchronisation or guarantee of a consistent snapshot while applications are writing.

## Resolve an uncertain handoff

The receiver records a pending receipt before invoking cPanel. While it is pending, the receiver retains the private package for inspection and refuses further transfers for that account. On the receiver run `thebackup clone-status east alice`. Compare its `Run` value with the job in Activity and inspect the cPanel log. Wait until cPanel has stopped working on that transfer.

- If you have verified the resulting account, run `thebackup clone-resolve east alice RUN --confirm-verified` with the full run identifier.
- If the first creation attempt left no account, use `thebackup clone-resolve east alice RUN --confirm-no-account`. This option cannot release an established clone.

Resolution removes the retained staging package and records your check. It never invokes a restore. The next manual or scheduled run checks the current identities again.
