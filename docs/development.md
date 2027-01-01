# Development

Build TheBackup, test it and find your way in the code.

## Build and test

You need Go 1.27.5 or newer, Bash, Perl, Node.js for the JavaScript syntax check and Docker for the Linux tests. The pages of the panel are part of the program, and no npm packages are needed.

```sh
bash packaging/build.sh          # the complete package, in dist
bash tests/code.sh               # formatting, static checks, known vulnerabilities, Go tests
bash tests/linux.sh              # everything else, in containers
bash tests/linux.sh dns queue    # only these two
bash tests/linux.sh --list       # the names of all tests
```

GitHub runs both scripts for every change, with the Linux tests split into eight parts.

The build writes the Linux x86-64 package with the backup engine and all licences. The engine is [restic 0.20.0](https://github.com/restic/restic/releases/tag/v0.20.0), which `packaging/restic.sh` builds with Go 1.27.5 and security updates to the SFTP, networking and crypto dependencies. It has a different digest than the download from the restic project, and the package accepts only that exact file. Restic and its dependencies retain their own licences. `packaging/release.sh` publishes a version on GitHub.

Go tests that store data need restic. Set `TEST_RESTIC` to its path, otherwise they are skipped. Set `TEST_PERFORMANCE=1` to include the 64 MiB storage test and a 16 MiB comparison of archive size, additional packed bytes and verification time. The comparison uses the same mix of repetitive and random data for each format.

The Linux tests need about 1 GB of memory for each one that runs at the same time. `TEST_JOBS` sets how many do, 4 by default. The first run downloads the images, [rclone](https://rclone.org/) and [Versity Gateway](https://github.com/versity/versitygw). The containers have no network. They exercise SSH/SFTP over loopback, Linux user IDs, the Unix socket, CGI requests, scoped jobs, account filters, repository recovery and the install scripts. Test doubles stand in for cPanel registration, UAPI, systemd and the account packager.

The two-step verification test runs the service, CGI and CLI with separate Linux identities. It checks enrolment, login-code replay, concurrent recovery-code use, restart, sign-out, privileged reset, protected downloads, CLI exceptions and fresh setup after vault import.

`tests/renamed.sh` gives accounts another name the way cPanel does. It checks that backups, schedules, shared jobs and reseller access go on, that older backups open, that an interrupted rename is finished, and that a new account with the former name gets a history of its own.

`tests/deleted.sh` deletes synthetic accounts and moves their clock instead of the system time. It checks that nothing goes without a rule, without a delivered email or before seven more days, that an offline copy stops the whole removal, that a removal continues after the service was killed, and that protected backups, returning accounts and neighbours keep theirs. `deleted-changes` covers what can change in between: a renamed account, a second administrator, slow storage, an unreadable rule and accounts of cPanel that cannot be read for a while.

The orphan retention tests create fresh encrypted repositories, backdate synthetic backups and check that expiry leaves the replacement customer and neighbouring account unchanged. They exercise local and loopback SFTP repositories, read-only and disabled destinations, protected copies, archive pairs, unrelated snapshots, incomplete account removal, a returning home directory, metadata changes during a check and service interruption. The current customer browses and exports files during a stalled check on a previous history. A simulated primary failure after secondary cleanup requires a fresh review.

The activity test backdates synthetic records in an isolated container. It checks preview counts, stale approvals, paused and automatic cleanup, role isolation, retained monitor membership and file recovery. It also compares the encrypted repository before and after cleanup. The replacement-host drill checks that history cleanup stays paused and a timed protection survives a rebuild. With `TEST_PERFORMANCE=1` the Go suite measures the recent-jobs list and cleanup preview for 100,000 activity records across 1,000 accounts.

The `install-faults` test ends the installer and the uninstaller before each of their steps, as a power cut would, and runs them again. It also fills the disk, drops the connection, lets a cPanel step fail and starts two installations at once. `install-alma` repeats a part of it with the older Bash and coreutils of AlmaLinux 8. A small stand-in replaces the program in both.

The monitoring test holds a synthetic backup in the packager for at least a minute, queues a second job and lets a third become overdue. It captures mail locally, checks the counts and restarts the service before clearing the last alert. With `TEST_PERFORMANCE=1` the Go tests also time 1,000 monitors over 100,000 catalogue entries.

The Go tests of the queue run the real queue loop with a small script in place of the backup engine. Many accounts, several callers, restarts, a hanging account and a full disk must not lose a job, run it twice or leave it running. With `TEST_PERFORMANCE=1` they also time one look at the queue of 1,000 accounts.

The hook tests run real programs under the dedicated unprivileged user. They cover permissions, program replacement, failures, timeouts, cancellation, retry attempts, shared jobs and downloads after a failed notification. The shared-job test interrupts the service during both hook phases and checks that it never repeats a running program. The clone test checks the order of whole-job and account events across two hosts. The two-host drill checks that imported hooks stay disabled. Linked schedule tests cover manual runs, circular links, immediate chains, failed notifications, delayed starts across restarts, disabled jobs and a scheduled transfer to a second host.

The privacy test checks isolated acknowledgements, stale reviews, startup permissions and previously prepared downloads. It also checks that a blocked browser download opens the acknowledgement screen without returning account data.

The reseller test changes permissions during export, cancels waiting work, reassigns an account, reuses an owner name and checks that old downloads and reviews stay unavailable. The MariaDB test verifies a reseller restore with downloads disabled. The two-host drill checks that a rebind keeps server restrictions and removes the former owner’s access.

The conditions test runs local restores as separate Linux users. It checks stale decisions, restarts, reseller isolation, in-place recovery and undo. The two-host recovery drill verifies that a replacement server enforces the recovered conditions as soon as the account is active.

The mail tests run Dovecot locally with synthetic messages and no network listeners. The large inventory test times complete panel requests for 10,000 synthetic addresses. It takes the backup engine offline to check that an open preview cannot authorise a write. The restricted mailbox test uses Exim routing checks, exercises a lost response and a restart, and checks that neighbouring addresses still route normally. The cPanel API adapter simulates suspension and outgoing hold settings. They recreate an address in both Maildir and mdbox, recover messages, check quota changes and undo through Dovecot’s quota plugin, and verify that another account’s mail stays intact.

The mail exclusion test checks both recovered files and a gzip archive for unwanted message bodies. It verifies subscriptions, retained flags and nested folders, and checks that an unsafe link prevents publication. The `mail-scale` test is larger and runs on Docker’s native architecture. It measures capture time, logical snapshot size and restore time, then compares the full content of 4,008 retained messages across Maildir and mdbox. The synthetic workload has equal numbers of new messages in Sales and Trash. The size reduction depends on the proportion of mail in excluded folders.

The archive tests check extracted contents, SHA-256 digests, download permissions, failed builds, expiry and recovery with a disconnected primary. The two-host drill checks that the rebuilt archive matches the mirror byte for byte. The `restorepkg` test uses a local adapter.

The `group-scale` test times three membership previews on 1,000 synthetic accounts. It checks all 100 expected names and verifies the owner of 500 customers. It then links ten jobs to one filter and checks the exact 100 accounts joining and 100 leaving each job. Previews must leave job settings and repositories unchanged.

The forwarding test calls Exim in address-testing mode (`-bt`) to verify routing before restore, after restore and after undo. It sends no messages. A simulated cPanel API reads and changes the same private routing tables.

The mail rules test uses encrypted snapshots, synthetic cPanel API responses and real Exim address and filter tests (`-bt` and `-bf`). It verifies recipient selection, rule order, existing mailboxes, revoked access, interrupted changes and undo. No mail is sent. It also checks that 99 mailbox inventories use four batched calls.

The DNS test restores a synthetic zone from an encrypted repository. BIND validates the zone files and the test compares their contents after undo. A local adapter simulates cPanel's domain list and DNS functions.

The cron tests use real Cronie tables and synthetic cPanel accounts. The containers leave the scheduler stopped. `cron-alma` repeats the Alpine checks on AlmaLinux 8.10 with Cronie 1.5.2. The tests cover account isolation, stale reviews, replacement, merge, undo and invalid tables.

The SSL test creates a temporary certificate authority and two nginx sites inside an isolated container. A local adapter simulates cPanel's API. OpenSSL checks the certificates actually served on loopback.

The FTP test uses a real ProFTPD server over TLS on loopback. It checks which files a restored login can retrieve, including after an undo. A local adapter simulates the cPanel FTP API.

The `ftp-quota` test checks quota enforcement on Docker's native architecture. It verifies the Pure-FTPd source archive against Alpine's published checksum and builds with quotas enabled. The test restores a synthetic login from an encrypted snapshot and uses its directory, credential and quota in Pure-FTPd. A 1 MiB limit must accept a 4 KiB upload and reject a 1,100 KiB upload.

The Linux suite runs `tests/clone.sh` with two separate filesystems and an isolated loopback network. It uses real SSH, host key checks and forced commands. Simulated cPanel programs create and refresh a synthetic account. The test interrupts a transfer, verifies encrypted block reuse, replaces a damaged block, compares the resulting file, checks an automatic refresh and refuses account reuse, a conflicting domain, owner changes, revoked access and an unconfirmed earlier restore.

The `databases` test runs real MySQL 8.0 and MariaDB 10.11 engines without network access. The MariaDB queue test uses a stand-in for the WHM API and a synthetic cPanel package. It covers permission revocation, cancellation, service interruption, temporary login cleanup and cross-account isolation.

The `database-users` test starts MariaDB 10.11 and MySQL 8.0, each in a separate container. Only the local database socket connects it to the test client. The tests verify access with real SQL queries, preserve a neighbouring account, handle lost responses and check encrypted undo after a restart. Set `TEST_PERFORMANCE=1` to time a 205-login capture, inventory and grant review on both engines.

The `postgres` test uses PostgreSQL 16. It also checks database-user creation, limited privileges, grant verification and undo. The test uses local peer authentication, real tar dumps and a simulated cPanel API. It checks that filtered recovery points omit other databases, grants and user files, that revoking permission blocks downloads and that a restore preserves both the source and a neighbouring account’s data.

The replacement tests are `switch-mariadb`, `switch-mysql`, `switch-postgres` and `switch-postgres-10`. The last one uses PostgreSQL 10, the version of AlmaLinux 8. `switch-mariadb-myisam` and `switch-mysql-myisam` repeat the whole run with MyISAM tables. They also replace a database with a damaged table and stop a move halfway, which must never count as a success. They check changed data, active connections, grants, revocation, undo after restart and service loss after a committed switch. The MySQL and MariaDB run also replaces a database and undoes it while a simulated website adds orders, empties four cache tables and runs slow queries. Every accepted order must survive. The PostgreSQL run connects a program to the database as soon as it was replaced. Set `TEST_PERFORMANCE=1` to time the review, switch and verification with 100,001 live rows.

Set `TEST_PERFORMANCE=1` when running the standard PostgreSQL test to add a million-row table. The test measures two captures separated by a one-row edit, restores the second capture and compares the entire table with an ordered binary export. Times include queue polling. The synthetic rows compress well, so use a representative workload to estimate production capacity.

The `object-lock` test uses Versity Gateway 1.12.0, which enforces version retention on loopback. The test hides current indexes, replaces a configuration, verifies recovery from the earlier versions and checks a protected secondary with an independent key. No hosted account is used.

The `upkeep` test lets backups expire in a primary and a second copy. It checks that a scheduled backup starts the cleanup and the full check when they are due, that both places shrink, and that the check finds a damaged block in the second copy.

The storage tests check profile access, local and SFTP volume limits, secondary creation and recovery. They compare more than 1,000 S3 objects against the files on disk and exclude a larger neighbouring prefix. They check that a full primary stops before account packaging, a blocked secondary preserves the primary, and recovery works at the limit. They replace a synthetic repository with a different one that accepts the same password and check that the original identity is enforced. They also recover a downloadable archive from a read-only secondary while the primary is offline.

The Linux suite exercises WHM account creation from an incremental point and a compressed secondary copy. It checks refusal of partial packages, a returning account, changed conditions, service interruption, a misleading success exit and a failed transfer. The restore adapter extracts a real archive, creates a Linux user and installs the saved files. The test compares their contents and ownership and checks the neighbouring account.

The account scale test times a compressed capture and a restore with the primary offline. It verifies checksums and ownership for 4,096 sample pages and a 64 MiB file of random data. The times include queue polling and a local cPanel adapter.

The `recovery-history` test creates three synthetic accounts in succession under one username and Unix ID. It verifies private browsing, CGI downloads, unchanged repository checksums, isolated enrolment, stale approvals and recovery from an earlier secondary on a clean host. The Linux suite also measures the WHM list against 1,000 synthetic accounts and checks that a change between requests is visible.

A separate drill uses two containers. Only the test repositories and a separately mounted vault key survive between hosts. The replacement host rebuilds a lost primary, recreates an account from the read-only mirror and verifies that the new user stays locked out until review. It checks the recovered protections and expiry hold.

## Find your way in the code

`main.go` reads the command line. Everything else is in `internal`, one folder per topic. Go refuses to build when two folders need each other, so each one only uses folders above or beside it in this table.

| Folder | What it holds |
| --- | --- |
| `refuse` | Errors that people can act on, each with its own HTTP status |
| `system` | Private files, paths, free space, and work as another Linux user |
| `plan` | What to back up, when, and how long to keep it |
| `account` | The accounts of the server, and calls to cPanel |
| `storage` | The backup engine, and storage on the server, over SFTP and on S3 |
| `job` | The state of an account, its jobs, and which backups expire |
| `files`, `cron`, `dns`, `ssl`, `ftp`, `mail`, `database` | Restoring one kind of data each |
| `capture` | Collecting everything that belongs to a backup |
| `groups` | Shared jobs, and the filters that choose their accounts |
| `access`, `mfa` | Permissions, conditions, notices and two-step verification |
| `clone`, `hooks`, `monitor`, `update` | The standby server, your own programs, warnings and new versions |
| `history`, `recovery` | Earlier accounts with the same name, and moving to a new server |
| `service` | Everything that runs: requests, permissions, the queue and the schedules |

Outside `internal`, `panel` holds the pages with their texts, `packaging` the installer and `tests` the container tests.

The service answers on a local socket and uses the router of [Laravel Go](https://laravel.com/go) for it, only as a library. There is no database, no session and no page of the framework. A request takes this way:

1. `serve.go` belongs to the program that asks, which is a page or `thebackup ctl`. It takes the action, the account and the session out of the JSON and sends the rest to an address such as `/accounts/alice/restoreDNS`.
2. `http.go` is the entrance. Any program on the server can connect, so only the address, two headers and the Linux user of the connection count.
3. `routes.go` lists every action, in groups by topic. The group says who may ask and which steps come first.
4. `middleware.go` holds these steps: the limits of a pilot, two-step verification, privacy notices, the account with the rights of the caller, and the few places for reading backups.
5. A small handler does the work. Its input type names exactly the fields that the action uses. Handlers are next to the code of their topic, or in a file such as `dns_routes.go`.

To add an action, write its handler and one line in `routes.go`. Work for the queue goes through `queue` in `queue_routes.go`. It checks the account and the rights once more under its lock, asks for the restore conditions and saves the job. `actions_test.go` repeats the lists of actions, so that none opens to customers by accident, and checks that the pages only send known fields.

`answers_test.go` compares thousands of answers with `testdata/answers.txt`: every action for the administrator, a customer, a reseller, a neighbour and a stranger. Run it with `bash tests/linux.sh answers`. The file changes only when a right, a status or a text is meant to change.

`queue.go`, `execution.go` and `fairness.go` decide which job runs next, how it runs, and the limits between accounts.

## Languages

The panel is in English and Greek. It opens in English. Use **EN** or **ΕΛ** at the top right to switch. The browser remembers the choice separately for WHM and cPanel.

Every text is in `panel/i18n/el.json` and `panel/i18n/en.json`. The service writes its messages in English, and `panel/i18n/service.el.json` holds their Greek translations. A message without a translation appears unchanged. `go test` fails when a text is missing in either language, is no longer used, or when a new service message has no translation. The command line stays in English. Email alerts contain both languages, English first.

## Lab setup

Use a fresh x86-64 cPanel host with Jupiter, systemd and synthetic accounts, and [install](../README.md#install) TheBackup there. The installer checks every file of the package, installs under `/usr/local/thebackup`, registers the WHM and Jupiter entries and starts the service. After an interruption, run the same script again. It continues, or it brings the previous version back.

The installer stops if a plugin file, WHM icon or service path is already occupied. It records the installed files and WHM registration in `/usr/local/thebackup/installed.sha256`. While it works, `/usr/local/thebackup/unfinished` says what was interrupted. The included `uninstall.sh` checks the manifest before stopping the service, and does not interrupt a running backup or restore unless you add `--now`. If a file changed, inspect the difference before proceeding. Removal keeps account configuration, keys and repositories. The local coexistence test uses a simulated neighbouring plugin and an independent encrypted repository.

Prepare a new, empty repository per account. For SFTP, configure a dedicated SSH alias for root with a restricted key, batch mode and a verified host key. Keep repository paths outside user-writable directories. Never put passwords in a repository URL. In WHM, open **Accounts → Choose accounts**. The built-in local destination uses private server storage. For an additional option, create a root-owned file named `/etc/thebackup/destinations` with mode 0600. A file containing `{"offsite":"sftp:backup-lab:/backups"}` makes **offsite** available in WHM. The service appends the account name and initialises a repository with a separate key. WHM enrolment takes effect immediately.

For command-line enrolment of a synthetic account named `labuser` with the SSH alias `backup-lab`, run the following in the lab.

```sh
cd /usr/local/thebackup
./thebackup enrol labuser sftp:backup-lab:/backups/labuser
systemctl restart thebackup
```

For S3-compatible storage, configure an HTTPS repository prefix and set the appropriate provider variables in the root-owned file `/etc/thebackup/labuser.env` with mode 0600 before enrolment. Use one literal `KEY=value` per line. The adapter accepts `AWS_ACCESS_KEY_ID`, `AWS_SECRET_ACCESS_KEY`, `AWS_SESSION_TOKEN` and `AWS_DEFAULT_REGION`. The same environment applies to that account’s secondary copies. Capacity checks need path-style HTTPS access, the correct region and permission to list that repository prefix in a general-purpose bucket. Checks reject redirects. Only numeric loopback endpoints in the lab may use HTTP.

For an administrator-only directory, use `./thebackup enrol-directory reports /srv/reports sftp:backup-lab:/backups/reports`. Use a trusted tree with a root-owned path. The source must be separate from the repository. The capture stays on one filesystem. Administrators can browse and download the content or run `./thebackup recover reports "$POINT"` to recover it privately.

For command-line setup of a secondary, run `./thebackup add-copy labuser mirror sftp:second-lab:/backups/labuser`. Update the recovery vault and restart the service. In **Settings → Check and repair**, choose **Update the copies**. Each new backup copies available recovery points before expiry runs. If a copy fails, the primary keeps its history. Each secondary uses its own key. Primary expiry never removes secondary data, so monitor storage separately.

An absolute local directory works for testing. Enrolment creates a new key and initialises a repository. It does not import an existing backup set. Add `--reseller` only if you intend to give the current reseller access. Restarting interrupts active work, so enrol accounts before scheduling jobs.

Keep `/etc/thebackup` and `/var/lib/thebackup` root-owned with mode 0700. Preserve credentials and keys separately from the account data. Never share them in an issue. The service identifies local callers by Linux UID. Without two-step verification, any process running as the enrolled user can use that user's recovery permissions, including hosted applications. Hiding a menu item does not revoke those permissions. Turning the `thebackup` feature off hides the icon and closes the cPanel page, also for team users whose role leaves it out. To end access completely, switch the account off or remove its permissions in WHM.

A capture uses cPanel's `pkgacct --incremental` in a fresh private directory. Plan space for the full source package on every run. Restic deduplicates stored blocks. Preflight checks use the last known size, so allow for growth and the initial capture. Keep extra free space for exports and restores.

Schedules repeat within the selected local day. Short months use the last valid date. A repeated hour runs once. A run time that passed while the service was off is made up once at the next start. Failure alerts use the local sendmail interface. Leave the address blank to keep email off.

Automatic expiry starts disabled. Once enabled, the next successful backup can remove unprotected recovery points outside the policy. Expiry skips points needed by waiting jobs and unexpired previews. These are local safeguards. For S3 protection, configure Object Lock separately. On a protected primary, automatic expiry keeps points within their lock window and checks them again after later backups. A separate repository prune frees the space, see `internal/job/upkeep.go`.
