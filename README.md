![TheBackup. Account backup and recovery for cPanel and WHM.](brand/banner.png)

# TheBackup

[![Tests](https://github.com/konstantinosbotonakis/thebackup/actions/workflows/tests.yml/badge.svg)](https://github.com/konstantinosbotonakis/thebackup/actions/workflows/tests.yml)

A backup plugin for WHM and cPanel. You choose which accounts have backups, and customers can get their own files, email and databases back. It is free, under the [MIT licence](LICENSE), and uses [restic](https://restic.net/) to store the backups.

> **This is an early release. Keep your existing backups in place.** TheBackup 0.1.0 runs on one real WHM server, next to JetBackup. Read [what has been tested](#what-has-been-tested) before you rely on it.

![One account in WHM: where its copies are, and the days you can go back to](docs/images/account.png)

## What it does

- **Backs up** whole accounts or only parts of them, by the hour, day, week or month. Every backup after the first stores only what changed.
- **Restores** files, email, databases, DNS records, certificates, cron jobs, forwarders and FTP accounts one by one. Most restores can be undone.
- **Saves** on the server, over SFTP or on S3 storage, with second copies in other places. Encryption is optional and off by default.
- **Brings accounts back** after they were deleted, or on a new server.
- **Lets customers and resellers** restore by themselves. You decide what each of them may do.
- **Warns you by email** when a backup fails or did not run.

The panel is in English and Greek.

| | |
| --- | --- |
| ![The list of accounts in WHM](docs/images/accounts.png) | ![Choosing which accounts have backups](docs/images/choose.png) |
| ![Choosing what to restore](docs/images/restore.png) | ![What a customer sees in cPanel](docs/images/customer.png) |

The pictures show sample accounts.

## Compared with JetBackup

JetBackup is the established product, with paid support and more storage types. TheBackup is free and still an early release. Both can run on the same server.

[![Comparison of TheBackup 0.1.0 and JetBackup 5.4 by price, features and storage. The same table as text is on the linked page.](docs/images/comparison.png)](docs/comparison.md)

[The same table as text, with sources](docs/comparison.md)

## Install

You need a server with cPanel, WHM and the Jupiter theme, on a 64-bit Intel or AMD processor. Run this as root:

```sh
cd "$(mktemp -d)"
url=https://github.com/konstantinosbotonakis/thebackup/releases/latest/download/thebackup-linux-amd64.tar.gz
curl -fsSLO "$url" && curl -fsSLO "$url.sha256" && sha256sum -c thebackup-linux-amd64.tar.gz.sha256 &&
  tar -xzf thebackup-linux-amd64.tar.gz && ./thebackup-*/install.sh
```

The package contains everything, including the backup engine. JetBackup and other backup tools can stay installed.

### Your first backup

1. Open WHM, search for **TheBackup** and select **Choose accounts**. No account has backups until you choose it.
2. Open an account and select **Back up now**.
3. In **Settings**, set the schedule, how many backups to keep and the email address for alerts.
4. In **Storage**, add a place outside this server. A backup on the same disk does not help when the disk fails.
5. Restore something small. **Restore a copy** puts files in a new folder and changes nothing else.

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

## Guides

| Guide | What it covers |
| --- | --- |
| [Backups](docs/backups.md) | Choosing accounts, jobs, schedules, encryption, how long to keep backups, deleted accounts, alerts |
| [Restore](docs/restore.md) | Files, email, databases, DNS, certificates, cron jobs, forwarders and FTP accounts |
| [Customers and resellers](docs/customers-and-resellers.md) | What they see, permissions, notices and two-step verification |
| [Storage](docs/storage.md) | SFTP, S3, second copies, space limits and locked storage |
| [Recovery](docs/recovery.md) | A new server, a missing account, a username that was used before |
| [Standby server](docs/cloning.md) | Copying accounts to a second server on a schedule |
| [Automation hooks](docs/hooks.md) | Running your own programs before or after a job |

## What has been tested

On one real WHM and cPanel server TheBackup has taken scheduled backups, restored files, email and MySQL databases with undo, deleted and brought back a complete test account, removed the backups of a deleted account and delivered its email alerts.

These parts have only been tested in containers with simulated cPanel programs, not on a real server:

- Bringing accounts back on a different server, and cloning to a standby server
- Second copies on SFTP and S3 storage
- Restoring DNS records, certificates, FTP accounts, cron jobs and forwarders one by one
- PostgreSQL databases and reseller access
- Two-step verification, shared jobs, automation hooks and the comparison of two backups
- Removal, and the first installation on a fresh server

[Compatibility and release status](docs/status.md) lists every area and what is missing.

## Security

The service runs as root. The code had an internal security review in December 2026, not an independent one. Please report weaknesses [in private](SECURITY.md), never in a public issue.

## Questions, bugs and code

Open an [issue](https://github.com/konstantinosbotonakis/thebackup/issues) for questions and bugs. [Development](docs/development.md) explains how to build TheBackup, run its tests and find your way in the code.

TheBackup is an independent project by Konstantinos Botonakis. It has no connection to cPanel, WebPros or JetApps. cPanel, WHM and JetBackup are trademarks of their owners.
