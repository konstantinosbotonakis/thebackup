# Security

TheBackup runs as root and holds copies of customer data, so please report weaknesses in private.

**[Report a weakness](https://github.com/konstantinosbotonakis/thebackup/security/advisories/new)**. You need a GitHub account. Only you and the maintainers can read the report, and the answer appears there too. Do not open a public issue.

## What helps

- The version, from `/usr/local/thebackup/thebackup version`
- Who can use the weakness: a customer, a reseller, someone with a shell on the server or someone from outside
- The steps, and what happens

Try it only on a server and accounts that belong to you. Leave out passwords, keys, backups and customer data.

## Which versions get fixes

Only the newest release. `/usr/local/thebackup/thebackup update` installs it.

## What TheBackup protects

- A customer reaches only their own account, and only what the administrator allowed.
- A reseller reaches only accounts that they own and that were given to them.
- The service listens on a local socket and on no network port. It identifies people by their Linux user.

Whoever has root on the server can read everything, including the keys of encrypted backups on it. Any program that runs as a customer's user has the same access as that customer, unless [two-step verification](docs/customers-and-resellers.md#two-step-verification) is on.
