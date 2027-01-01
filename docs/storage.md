# Storage

Where backups are saved, second copies, limits and locked S3 storage.

## Storage in WHM

**Settings** shows where an account’s backups are saved, with the full address of the main backup and each copy. Only a WHM root administrator sees addresses or changes storage. The built-in **local** location uses `/var/lib/thebackup/repositories`. A local copy shares the server’s failure risk, so keep an independent copy off site.

1. Open **Settings → Add a second copy** for an account, or **Storage → Add save location** to prepare a place for later. TheBackup asks one question at a time.
   - **Hetzner Storage Box.** Turn on **SSH Support** for the box at Hetzner, then enter its username and password. TheBackup fills in the address and port 23, and compares the server’s fingerprint with the [list Hetzner publishes](https://docs.hetzner.com/storage/storage-box/general/).
   - **Another SFTP server.** Enter the server, port and login. Compare the fingerprint with the one from your provider before you continue. You can add TheBackup’s public key yourself instead of entering a password.
   - **S3 storage.** Enter the endpoint, bucket, region and access keys. TheBackup lists the bucket before saving. The keys stay in `/etc/thebackup/storage-credentials`, readable by root only. Use **Update keys** to replace them.
   - **Folder on this server.** Choose a folder that only root can write to, preferably on another disk.

   An SFTP password is used once to add TheBackup’s own public key to `.ssh/authorized_keys`. It is not stored. **More options** changes the folder and the name. TheBackup tests the connection before it saves anything. If a step fails, that step shows the reason from the server. **Remove** forgets an unused location and leaves its files in place. **New subfolder** creates a separate `thebackup-NAME` folder with its own limits under an existing location. You can still define locations by hand in `/etc/thebackup/destinations`, including SSH aliases from root’s configuration.
2. **Add a second copy** creates a new repository with its own key, without restarting the service. Locations that are already connected appear first. If the primary is in S3 storage, a copy in another S3 storage needs the same access keys. If you encrypt the copy, back up the updated recovery vault and keep its key separately.
3. Choose **Copy existing backups now**, or **Sync copies** later. Check **Activity** for the result, then **Storage → Check storage** for the identity and recovery point count. A successful connection only confirms that the repository opens and its metadata can be read. Use **Settings → Check all data** to read every block in the primary and in the secondaries, except those in S3 storage.
4. To recover when the primary is unavailable, choose **Recovery points** beside the secondary. Select a point, choose the archive format and collect the download in **Activity** within 30 minutes. Only the requesting administrator can fetch it. For accounts on a disaster recovery hold, use the offline commands below.

**Check storage** uses restic’s raw-data statistic for bytes referenced by snapshots. Provider billing may also include indexes, unused packs and retained object versions. For newly created repositories the service records the repository ID and rejects an unexpected ID even if the password works. Older repositories without a recorded ID are labelled accordingly.

| Access | Effect on operations through TheBackup |
| --- | --- |
| Active | Allows new backups, inspection, recovery, replication and configured expiry. |
| Read-only | Allows inspection and recovery without writing repository locks. Blocks new captures, normal replication, expiry and compaction. An offline rebuild can read a held account’s secondary into a fresh primary. |
| Disabled | Stops repository access and removes the destination from enrolment choices. Files already prepared for download retain their usual expiry. |

### Free up space

Expired recovery points keep using space until a cleanup. After a scheduled backup, TheBackup runs the cleanup by itself when the last one is a week old. **Settings → Free up space** starts it at once.

The cleanup removes data that no recovery point needs, from the primary and from every second copy. In the primary it also removes what failed backups left behind, once that is older than 24 hours. Published, protected and locked recovery points stay, and so does anything TheBackup did not mark itself. It leaves out second copies in read-only or disabled places. The service log says how many leftovers were removed.

Nothing runs by itself for an account without a schedule, or while automatic expiry is suspended after a recovery.

### Full checks

After a scheduled backup, TheBackup also reads all stored data of the account when the last full check is a month old. A failure sends the alert email of the account, and the check runs again after the next scheduled backup. Providers of S3 storage usually charge for downloads, so an account with its primary there is checked only when you choose **Settings → Check all data**. Second copies in S3 storage are left out of both. Like a backup, a cleanup or a check keeps other jobs of the same account waiting, and its settings cannot change until it ends.

### Check capacity and limit new writes

Only WHM administrators can measure remote usage or set limits. Opening **Storage** reads local configuration and disk usage. Remote checks run on request or before a write with an active limit.

| Location | What WHM measures | What **Limits** can set |
| --- | --- | --- |
| Local | Free space on the volume holding the destination | Percentage used |
| SFTP | **Check capacity** asks the server for space available to the SFTP user. A new folder can show the parent volume until its first backup. | Percentage used |
| S3 compatible | **Measure usage** counts current objects and their bytes under the selected account’s repository prefix. | MiB per repository |

A disk threshold uses the volume’s total space minus space available to an ordinary user. This counts reserved space as unavailable. For SFTP, configure root’s SSH alias with a verified host key and create the remote base directory first. The server must support `statvfs@openssh.com`. TheBackup requests the SFTP subsystem without running a remote shell. A missing host key or unavailable reading stops a write that depends on the check.

For S3, a budget of `10240` means 10 GiB for **each** repository under that destination. Measurements include packs, indexes and other current objects in that prefix. Older object versions, incomplete multipart uploads and provider fees are outside the count. The provider may charge for [ListObjectsV2](https://docs.aws.amazon.com/AmazonS3/latest/API/API_ListObjectsV2.html) requests. A check reads up to 1,000 pages of 1,000 objects, with a 60-second timeout. Incomplete listings block writes when a budget applies.

Change settings between jobs. The lowest nonzero parent or child limit applies. Zero removes the limit at that level. Connection limits apply per restic operation. WHM’s queue settings control how many jobs can run together.

TheBackup checks usage before creating repositories, capturing backups and copying data. At or above the limit, new writes stop. Existing points remain available for recovery if the destination allows reads. A transfer already underway can cross a threshold, and the provider may report delayed usage. Leave enough headroom for the largest transfer. If a secondary copy reaches its limit, check **Activity** for the primary backup result. Resolve the space issue, then run **Storage → Update the copies**.

Access modes alone cannot give a backup provider-enforced protection. Keep repository maintenance separate from unlocked reads. If an endpoint changes on the server, review its settings and existing repositories before resuming enrolment. Existing accounts keep their stored repository addresses. The configuration vault uses its own destination and schedule.

## Protect S3 recovery points

**A Compliance lock is irreversible until it expires.** A version can continue to incur storage charges even after a newer upload or a delete marker hides it. Keep the encrypted recovery vault and its key separately. Losing the repository key makes protected data unusable.

1. Prepare a dedicated S3 prefix with versioning enabled, a default **Compliance** retention rule and no active lifecycle rules. Check this at the provider. TheBackup leaves bucket settings unchanged. Governance mode cannot meet this requirement.
2. In **Storage**, choose **Limits** for the destination. Set **Object Lock minimum (days)** and confirm the cost warning. Save the settings and refresh the recovery vault. Zero leaves the choice to the parent. The longer parent or child period applies. A saved period can only increase.
3. Enrol a new repository there or add a secondary. Use a fresh prefix with no unversioned data. Existing repositories need a recorded identity and versioned, Compliance-protected files. Setting a policy alone does not establish that a previous backup has protection.
4. Run a backup. Under **Storage → Protected sets**, select the new set and choose **Verify set**. Check the minimum protection date and perform a test recovery. A partial job or an unverified index needs investigation.
5. For a job that must have a protected destination, set **Require S3 Object Lock (days)** in **Backup jobs** or the default account’s **Settings**. The worker checks for an active, compliant destination before reading the account. In a shared job, each account must qualify independently. A zero job setting still honours destination protection.

The job editor adds 20% to the longest daily, weekly or monthly retention window and rounds up. It uses seven days per week and 31 per month. Seven daily points require at least nine days when a job lock is specified. **Last** counts points and has no fixed duration. Allow for infrequent schedules, missed runs and manual backups when choosing the lock period.

Each protected backup, sync or compaction checks the repository and records the exact S3 versions of its configuration, encrypted keys, indexes, data packs and snapshots. TheBackup extends short locks on reused files and protects an encrypted recovery index. The longest applicable window covers shared files. Repeated runs can therefore extend retention and incur additional object requests. Check provider charges and limits first. TheBackup never requests a retention bypass or removal of an earlier version.

The S3 credentials need the usual repository permissions plus bucket versioning, Object Lock and lifecycle inspection, listing object versions, reading specific versions and reading and extending object retention. See [S3 permissions](https://docs.aws.amazon.com/AmazonS3/latest/userguide/using-with-s3-policy-actions.html) and [Object Lock](https://docs.aws.amazon.com/AmazonS3/latest/userguide/object-lock.html). Ordinary repository operations stop if a locked destination loses Compliance mode or reports active lifecycle rules. An explicit provider response that lifecycle inspection is unsupported leaves that check to the operator. Access denial stops the operation.

### Recover when current objects are missing or damaged

WHM administrators can use **Storage → Protected sets** for a primary or secondary repository. Choose a set created before the incident, verify its encrypted index and select a recovery point. **Choose archive → Prepare download** rebuilds the repository in a private local directory, verifies its identity, checks all stored data and compares the recovery points with the index. Collect the archive from **Activity** within 30 minutes. The download is unencrypted. Customers and resellers cannot list or use protected sets.

The same recovery is available to root on a replacement host after importing the vault. The following commands list the sets, inspect one and recover a snapshot to a new private location. Replace the capitalised identifiers with the full returned IDs. For a secondary, append its label to each command.

```sh
thebackup locked-sets USER
thebackup locked-points USER SET_ID
thebackup recover-locked USER SET_ID SNAPSHOT_ID
```

An independent staging copy requires space for the whole encrypted set and the recovered files. No command above replaces current objects or removes delete markers. Read-only storage permits this workflow. Disabled storage blocks it. A set can remain recoverable after the guaranteed period ends if all its versions still exist.

One protected set supports up to 250,000 repository files and a 64 MiB encrypted index. Version discovery reads up to 100 pages of 1,000 versions and delete markers. These are safety bounds. Check **Activity** for any failure and keep a separate recovery copy.
