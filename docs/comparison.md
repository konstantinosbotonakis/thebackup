# TheBackup and JetBackup

This page compares TheBackup 0.1.0 with JetBackup 5.4. The JetBackup details come from its website and guides, read on 25 December 2026. Prices and features change, so check there before you decide.

JetBackup is the established product, with support around the clock and more storage types. TheBackup is free and open, and still an early release. Both can run on the same server.

A star means that the feature works in our tests with simulated servers but is not proven on a real one yet.

| | TheBackup 0.1.0 | JetBackup 5.4 |
| --- | --- | --- |
| Price | Free, MIT licence | [$8.95 a month or $89.95 a year](https://www.jetbackup.com/pricing/), per server |
| Accounts per server | Unlimited | [Unlimited](https://www.jetbackup.com/pricing/) |
| Track record | Early release, one real server | Established product with [24/7 support](https://www.jetbackup.com/pricing/) |
| Control panels | cPanel and WHM | [cPanel, DirectAdmin, Plesk, Webuzo and more](https://www.jetbackup.com/pricing/) |
| Saves only what changed | Yes | [Yes](https://docs.jetbackup.com/v5.4/adminpanel/backupJobs.html) |
| Restore files, email and databases one by one | Yes | [Yes](https://docs.jetbackup.com/v5.4/userpanel/restoreAndDownload.html) |
| Undo a restore | [Most restores](restore.md) | By restoring an earlier backup, such as [one taken on demand](https://docs.jetbackup.com/v5.4/adminpanel/accounts.html) |
| Compare two backups of a site | Yes\* | Not in its guides |
| Customers restore by themselves | Yes | [Yes](https://docs.jetbackup.com/v5.4/userpanel/restoreAndDownload.html) |
| Optional encryption | [Yes](backups.md#encryption) | [Yes](https://docs.jetbackup.com/v5.4/adminpanel/encryptedbackups.html) |
| Two-step verification | [Yes](customers-and-resellers.md#two-step-verification)\* | [Yes](https://docs.jetbackup.com/v5.4/adminpanel/settings.html) |
| Account filters and automation hooks | [Yes](hooks.md)\* | [Yes](https://docs.jetbackup.com/v5.4/adminpanel/Hooks/Hooks.html) |
| Where backups go | [This server, SFTP\*, S3\*](storage.md) | [Server, SSH, SFTP, FTP, S3, Google Drive, Dropbox, OneDrive](https://docs.jetbackup.com/v5.4/adminpanel/Destinations/destination.html) |
| Locked S3 storage against ransomware | [Yes](storage.md#protect-s3-recovery-points)\* | [Yes](https://docs.jetbackup.com/v5.4/adminpanel/immutableBackups.html) |
| Copy accounts to a standby server | [Yes](cloning.md)\* | [Yes](https://docs.jetbackup.com/v5.4/adminpanel/cloneJobs.html) |
| Bring accounts back on a new server | [Yes](recovery.md#bring-accounts-back-on-a-new-server)\* | [Yes](https://docs.jetbackup.com/v5.4/adminpanel/DisasterRecovery/disasterRecovery.html) |
| Restore a whole server with its system | Not yet | [Yes](https://docs.jetbackup.com/v5.4/adminpanel/DisasterRecovery/bmr.html) |
| Alerts | Email | Email, [Slack, Telegram, Microsoft Teams](https://docs.jetbackup.com/v5.4/adminpanel/Plugins/notificationplugins.html) |
| Languages | English and Greek | [Several, with community translations](https://docs.jetbackup.com/v5.4/adminpanel/localization.html) |

[Compatibility and release status](status.md) goes through the differences in detail.

JetBackup is a trademark of its owner. TheBackup is an independent project and does not read JetBackup's backups.
