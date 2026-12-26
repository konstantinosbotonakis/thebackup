# Automation hooks

A hook runs a local program before or after a matching operation. Only WHM administrators can configure hooks or see their results. The feature starts with no programs and no registrations.

1. Create a locked system user and primary group named `thebackup-hooks`. Use a non-login shell, no supplementary groups and no access to repository keys, customer homes or privileged commands. Keep this identity separate from hosting accounts.
2. As root, install the programs you trust in `/usr/local/libexec/thebackup-hooks`. Use root-owned directories with no group or world write access. For each program, use a root-owned regular file with group `thebackup-hooks` and mode `0750`. The service rejects links, set-ID files, file capabilities, unsafe permissions and files larger than 16 MiB. A script needs a working interpreter line. Keep its interpreter and dependencies under administrator control.
3. Open **Activity → Whole server → Automation hooks → Add hook** or use **Settings → Automation hooks**. Choose a program and compare its SHA-256 digest with your trusted copy. Choose the operation, when to run it and which details the program needs. Use **per account** for an individual account or directory, or **whole job** for a shared backup or clone. Choose **Enable this hook** when ready. Save without selecting it to keep a disabled registration.
4. Review the latest result in **Automation hooks**. Open **Settings → Backup jobs → Run history** for a shared run or **Activity** for an account attempt. If the program or service identity changes, verify the replacement and save the hook again. Removing a registration leaves the program on disk.

The server allows 32 hooks. Within each phase, hooks run in registration order. Each program has a timeout of 1 to 120 seconds. Choose the scope according to what the program does.

| Scope | When it runs |
| --- | --- |
| Per account | Once per matching attempt, including a fresh capture retry. Copying an existing point again does not repeat capture hooks. Existing registrations keep this behaviour. |
| Whole job | Once before the first account or after all queued accounts finish, including retries and account hooks. A run with no eligible work skips these hooks. |

A failed whole-job check stops all waiting accounts in that run. Changing a required check before the accounts start also stops the run. Whole-job hooks use one worker slot and run one at a time across the server. An after-hook can still finish while new starts are paused.

The server records each scheduled slot before adding accounts to the queue. If the service stops while adding accounts or running a before-hook, it cancels any waiting work for that interrupted run on restart. Check **Run history** before starting a replacement. A completed check stays recorded. An interrupted after-hook leaves the backup or clone result intact, and after-hooks that had not started run after the restart. The local history in `/var/lib/thebackup/shared-runs` stays outside the recovery vault.

- **Before** runs before the operation. A nonzero exit, timeout or failed program check stops that attempt and skips remaining before-hooks.
- **After** receives the operation result, including a failed or cancelled attempt. A failed before-hook sets `Blocked`. When a backup cannot start at all, for example without free space, its before-hooks are skipped and its after-hooks get the failed result. An after-hook failure appears separately and preserves the operation result, including any verified download or undo. Interrupted hooks are never replayed on startup. Design the program to tolerate interruption.
- **Events** cover backups, account clones, restores and undo, download preparation, catalogue refresh, explicit copy sync, integrity checks and storage reclamation. The offline `restore-missing` command runs restore hooks after checking the absent account, approval and package. Review its terminal output. File previews and fetching an already prepared download do not run hooks.

Programs receive one JSON object on standard input with `Event`, `When`, `JobID`, `Action`, `Attempt` and `Status`. Account events include `Account`. Select the plan ID option to include `PlanID` and, for shared work, `GroupRun`. Match `GroupRun` to the whole job’s `JobID`. The recovery point ID, UTC times, bytes and file counts are optional.

Whole-job events (`backupJob` and `cloneJob`) include `Scheduled` and `Counts`. They omit account names and point IDs. The optional `Definition` contains the saved job name, components, format and destination types or clone peer label. The optional size reports recorded backup bytes and files or the clone package size. A clone with status `Review` still needs a destination check.

Fields without a value are omitted. The service discards standard output and error. The program can still use the network and files available to its Linux identity. Only install reviewed programs that run in the foreground.
