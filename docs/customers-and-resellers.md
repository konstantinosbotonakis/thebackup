# Customers and resellers

What each of them sees, and what you can allow.

## What customers see in cPanel

In cPanel, browse a home directory by date, compare two versions or recover a file from before a change. **Restore a copy** creates a folder named `TheBackup-…` in the account's home. Review the result in **Activity**. Links and special files are skipped and the job reports a partial restore. A failed or cancelled copy can leave a partial folder. A prepared download is available to the requesting user for 30 minutes.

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

## Reseller access in WHM

Only a server administrator can link a reseller to a customer. Start in **Accounts → Reseller defaults**. These rules apply to linked accounts only. **Allow** and **Deny** can be overridden for individual accounts. **Never** blocks the action across the server. If you remove a **Never** rule, saved exceptions take effect again.

Select the customer and open **Settings → Reseller access**. Check the current cPanel owner, choose which permissions to inherit or override, then select **Review permissions**. Check the list before granting access. If ownership or the defaults change while you are reviewing them, start again.

Every linked reseller can see recovery history and activity for that account. The built-in rules allow home browsing, comparison, separate copies and home downloads. On-demand backup follows the customer setting unless you override it. The reseller and customer share an hourly limit. Other recovery actions start disabled.

- Home copies, downloads and in-place recovery require browsing. **Home backups may contain private messages, credentials and keys.** Turning off email recovery does not remove these files from a home copy.
- For each database engine, you can allow a restore to a new database without allowing a dump download, or allow downloads alone. Replacing a live database and undoing that change require both copy and replacement permissions for that engine. Database users and grants have a separate permission.
- Check the separate controls for messages, mailbox settings, mailbox restrictions, both types of forwarder, default addresses, global email filters, mailbox filters, DNS, SSL, FTP and cron. Reapplying restrictions also requires permission to restore mailbox settings. A customer’s self-service permissions do not grant these rights to a reseller.

Choose **Revoke access** to unlink the reseller. The service checks both identities and current ownership. A transfer does not give the new owner access. A grant change invalidates that reseller’s pending work, reviews, undo requests and download links for the account. Changing server defaults does this across linked accounts. A restore already applying changes may finish. Revocation cannot recall files already sent or copied. Update the recovery vault after changing permissions.

## User notices

In WHM, open **Accounts → User notices**. Enter a user agreement, a privacy policy or both. Each field takes up to 6,000 bytes of plain text. Review what users will see before saving. Leave a field blank to hide it. Both notices start off.

When either notice changes, cPanel users and resellers must acknowledge the new version before accessing their accounts or downloading prepared files. Declining leaves access locked. Jobs already accepted can finish. After accepting, choose **Backups → Privacy and terms** to reread the notices and check the acknowledgement time.

The service records one private receipt per Linux user. A reseller’s acknowledgement covers the accounts they manage. It does not acknowledge the notices for their customers. A process running under the same Linux user can also acknowledge them. The receipt cannot prove which person used the account.

For clients using `thebackup ctl`, a response with status 428 and a `Privacy` object requires a separate `acceptPrivacy` request. After review, send the returned `Approval`, set `Agree` to true for a displayed agreement and `AcknowledgePolicy` to true for a displayed policy. Omit the checkbox for any absent notice. Retry the original request after acceptance. A restore may still require its own confirmation.

The recovery vault saves the notices. Receipts stay on the original server, so users must acknowledge the notices again on a replacement host.

## Restore conditions

In WHM, open **Settings → Restore conditions** or **Accounts → Restore conditions**. Only server administrators can add, edit, disable or remove conditions. They apply across the server. With no enabled conditions, restores use their usual confirmation.

Add one statement per checkbox. For example, “I checked the destination and the backup date.” The limit is 24 conditions of up to 1,000 characters each. Text displays literally, including any markup. Clear **Require acceptance before restores and undo** to save a disabled draft.

Administrators, resellers and cPanel users must accept every enabled condition for each restore, including separate copies and undo requests. This does not grant any additional access. Previews and downloads keep their existing permissions. Each review lasts ten minutes and applies to one operator, account and request. Closing the review queues nothing.

When the active terms change, waiting restores with different terms stop with **Conflict**. Review the operation again to submit it under the new terms. A running restore continues. **Activity** records the operator’s role, number of conditions accepted and version. Compare the version with **Restore conditions** in WHM. History does not keep the text of old versions.

Clients using `thebackup ctl` receive HTTP 428 and a JSON review on standard output when acceptance is required. After reviewing the text, resubmit the same request with an `Acceptance` object containing the returned `Ticket` and an `Accepted` array of every item ID in display order. A ticket expires on service restart or after use. The service keeps up to 16 pending reviews per operator and account. A process running as the same Linux user can also submit requests. Acceptance records the account’s action, without verifying who was at the keyboard.

## Two-step verification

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

### CLI access

For a single interactive request, pass the JSON request on standard input. The prompt reads the authenticator or recovery code from the terminal with echo disabled.

```sh
printf '%s' '{"Action":"list"}' | ./thebackup ctl --verify
```

An automation client can instead pass one fresh code over a private pipe on file descriptor 3 and use `ctl --code-fd 3`. Close the pipe after writing the code. These options verify one ordinary request and return no reusable token. To keep existing root automation working, an administrator can clear **Require verification for the root CLI**. This exception applies only to ordinary root API operations. Security changes still require verification. Customer and reseller requests always follow their panel policy.

For multiple requests, a client can send `mfaUnlock` with `Auth.Code` over standard input, then include the returned `Security.Session` as `Session` on each request. Keep the token in memory and end it with `mfaLock`. A response with status 428 and a `Security` object means verification or setup is required. Privacy notices and restore conditions can still apply afterwards. A browser session cannot be reused by `ctl`.

The service relies on the Linux peer identity. Any process running as the same user shares that identity. Two-step verification makes stolen passwords useless, but it cannot fully protect against a program that already runs as the account. Protect the hosting account itself and never expose an active token to an application. Root can manage the host, access repository keys and run offline recovery commands outside the panel. This verification step cannot protect a compromised server administrator.

### Lost device or replacement host

Use **Use a recovery code** to sign in, then replace the device. **New recovery codes** invalidates all older codes and signs out other sessions. If a customer has no codes left, verify their identity before issuing a replacement. This disconnects the old device immediately. If they cancel setup or let the code expire, issue another code. In optional mode, the administrator can remove a pending setup requirement.

If the administrator loses both the device and the recovery codes, use a trusted root shell. Wait for running work to finish before stopping the service. In the disposable lab, run the following from `/usr/local/thebackup`.

```sh
systemctl stop thebackup
./thebackup reset-root-mfa --confirm-lost-device
systemctl start thebackup
```

Connect a fresh administrator device in WHM. The reset leaves customer and reseller requirements in place and restores root CLI verification. Device records are encrypted under `/var/lib/thebackup` with a separate root-only key. A vault restore carries the server policy and enrolment requirements to the new host. It leaves out authenticator secrets, session tokens and recovery codes. Set up the administrator again, review root automation and issue new setup codes to affected users after activating their accounts.
