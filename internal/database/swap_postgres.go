package database

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/user"
	"slices"
	"strconv"
	"strings"
	"syscall"

	"thebackup/internal/account"
	"thebackup/internal/plan"
	"thebackup/internal/refuse"
	"thebackup/internal/system"
)

type pgDBGrant struct {
	Role, Right      string
	Grantable, Owned bool
}
type pgDBState struct {
	Name, Owner, Encoding, Collation, Ctype, Space, ACL string
	ID                                                  uint32
	Grants                                              []pgDBGrant
	Connected, Unsafe                                   bool
}

// This connection never enters a customer database or reads a dump. It
// runs only fixed catalogue queries and the reviewed rename transaction.
// pg_dump and pg_restore use the unprivileged account and local peer auth.
func pgMaintenance(ctx context.Context, query string, out io.Writer) error {
	socket, err := postgresSocket()
	if err != nil {
		return err
	}
	owner, err := user.Lookup("postgres")
	if err != nil {
		return PostgresUnavailable
	}
	uid, e1 := strconv.ParseUint(owner.Uid, 10, 32)
	gid, e2 := strconv.ParseUint(owner.Gid, 10, 32)
	if e1 != nil || e2 != nil || uid == 0 || gid == 0 {
		return PostgresUnavailable
	}
	bin := "/usr/bin/psql"
	if _, err = os.Stat(bin); os.IsNotExist(err) {
		bin = "/usr/local/bin/psql"
	}
	cmd := exec.CommandContext(ctx, bin, "-X", "-qAt", "--set=ON_ERROR_STOP=1", "--no-password", "--host="+socket, "--port=5432", "--username=postgres", "--dbname=postgres")
	cmd.Env = []string{"LANG=C", "HOME=/nonexistent", "PGPASSFILE=/dev/null", "PGCONNECT_TIMEOUT=8", "PGAPPNAME=thebackup", "PGOPTIONS=-c search_path=pg_catalog"}
	cmd.Dir = "/"
	cmd.SysProcAttr = system.AccountProcess(&syscall.Credential{Uid: uint32(uid), Gid: uint32(gid), Groups: []uint32{}})
	cmd.Stdin = strings.NewReader(query + "\n")
	cmd.Stdout = out
	system.Isolate(cmd)
	if cmd.Run() != nil {
		return SwapUnsupported
	}
	return nil
}

func InspectPG(ctx context.Context, a account.Account, p Pair) (Inspection, error) {
	var info Inspection
	if !system.Username.MatchString(a.Name) || p.Engine != plan.PostgresEngine || !p.Valid() {
		return info, refuse.Denied
	}
	const metadata = `SELECT json_agg(row_to_json(result)) FROM (
 SELECT datname AS name,d.oid::bigint AS id,pg_get_userbyid(datdba) AS owner,pg_encoding_to_char(encoding) AS encoding,datcollate AS collation,datctype AS ctype,dattablespace::text AS space,coalesce(datacl::text,'') AS acl,
 EXISTS(SELECT 1 FROM pg_stat_activity WHERE datid=d.oid) AS connected,
 NOT datallowconn OR datistemplate OR datconnlimit<>-1 OR EXISTS(SELECT 1 FROM pg_db_role_setting WHERE setdatabase=d.oid)
 OR EXISTS(SELECT 1 FROM pg_shdepend WHERE dbid=d.oid AND refclassid='pg_authid'::regclass
 AND refobjid<>datdba AND refobjid<>'pg_database_owner'::regrole AND deptype IN ('a','i','o')) AS unsafe,
 (SELECT json_agg(json_build_object('role',CASE WHEN g.grantee=0 THEN '' ELSE pg_get_userbyid(g.grantee) END,
 'right',g.privilege_type,'grantable',g.is_grantable,'owned',g.grantor=d.datdba) ORDER BY g.grantee,g.privilege_type)
 FROM aclexplode(coalesce(d.datacl,acldefault('d',d.datdba))) g) AS grants
 FROM pg_database d WHERE d.datname IN ('%s','%s')) result;`
	var result system.Bounded
	if err := pgMaintenance(ctx, fmt.Sprintf(metadata, p.Live, p.Copy), &result); err != nil {
		return info, err
	}
	var rows []pgDBState
	if json.Unmarshal(result.Bytes(), &rows) != nil || len(rows) != 2 {
		return info, SwapUnsupported
	}
	info.pgACL = make(map[uint32]string, 2)
	var baseline string
	for _, row := range rows {
		if row.Owner != a.Name || row.ID == 0 || row.Unsafe || row.Grants == nil {
			return info, SwapUnsupported
		}
		if row.Connected {
			return info, SwapBusy
		}
		var image *dbImage
		switch row.Name {
		case p.Live:
			image = &info.Live
		case p.Copy:
			image = &info.Copy
		default:
			return info, refuse.Denied
		}
		var base []pgDBGrant
		for _, grant := range row.Grants {
			if !slices.Contains(pgPrivileges, grant.Right) || grant.Grantable || !grant.Owned {
				return info, SwapUnsupported
			}
			if grant.Role == a.Name || grant.Role == "" {
				base = append(base, grant)
				continue
			}
			if row.Name == p.Copy || !Login(plan.PostgresEngine, a.Name, grant.Role) {
				return info, SwapUnsupported
			}
			info.Grants = append(info.Grants, grant)
		}
		config := system.ReviewDigest([]any{row.Owner, row.Encoding, row.Collation, row.Ctype, row.Space, base})
		if baseline != "" && baseline != config {
			return info, SwapUnsupported
		}
		baseline = config
		info.pgACL[row.ID] = row.ACL
		image.Identity = strconv.FormatUint(uint64(row.ID), 10)
		count, err := PGCount(ctx, a, row.Name)
		if err != nil || count == 0 || count > 4096 {
			return info, SwapUnsupported
		}
		const tables = `SET search_path=pg_catalog;
 SELECT json_agg(n.nspname||'.'||c.relname) FROM pg_class c JOIN pg_namespace n ON n.oid=c.relnamespace
 WHERE c.relkind IN ('r','p') AND left(n.nspname,3)<>'pg_' AND n.nspname<>'information_schema'
 AND pg_get_userbyid(c.relowner)=session_user AND c.relacl IS NULL
 AND NOT EXISTS(SELECT 1 FROM pg_attribute a WHERE a.attrelid=c.oid AND a.attacl IS NOT NULL);`
		var names system.Bounded
		if err = pgClient(ctx, a, "psql", row.Name, strings.NewReader(tables), &names, "-X", "-qAt", "--set=ON_ERROR_STOP=1"); err != nil || json.Unmarshal(names.Bytes(), &image.Names) != nil || len(image.Names) != count {
			return info, SwapUnsupported
		}
		slices.Sort(image.Names)
		// Suppress the per-run random framing in this hash-only export. No
		// command or file ever receives the resulting SQL, only the digest.
		err = image.fingerprint(func(w io.Writer) error {
			return pgClient(ctx, a, "pg_dump", row.Name, nil, w, "--format=plain", "--restrict-key=TheBackupCheck", "--lock-wait-timeout=5s")
		})
		if err != nil {
			return info, err
		}
	}
	info.Access = baseline
	return info, nil
}

func SwitchPG(ctx context.Context, a account.Account, p Pair, info Inspection) error {
	if !system.Username.MatchString(a.Name) || !p.Valid() || p.Engine != plan.PostgresEngine {
		return refuse.Denied
	}
	left, e1 := strconv.ParseUint(info.Live.Identity, 10, 32)
	right, e2 := strconv.ParseUint(info.Copy.Identity, 10, 32)
	if e1 != nil || e2 != nil || left == 0 || right == 0 || left == right {
		return refuse.Denied
	}
	liveACL, ok1 := info.pgACL[uint32(left)]
	copyACL, ok2 := info.pgACL[uint32(right)]
	if !ok1 || !ok2 {
		return refuse.Denied
	}
	scratch := "tb_swap_" + system.Token()[:28]
	// Only server-derived identifiers enter SQL. Any failed rename or grant
	// aborts the transaction, including an unexpected owner or database OID.
	query := fmt.Sprintf(`BEGIN; SET LOCAL lock_timeout='5s'; SET LOCAL statement_timeout='15s';
 ALTER DATABASE "%s" RENAME TO "%s";
 ALTER DATABASE "%s" RENAME TO "%s";
 ALTER DATABASE "%s" RENAME TO "%s";
 SELECT 1/(CASE WHEN count(*)=2 THEN 1 ELSE 0 END) FROM pg_database
 WHERE pg_get_userbyid(datdba)='%s' AND ((oid=%d AND datname='%s' AND convert_to(coalesce(datacl::text,''),'UTF8')=decode('%x','hex'))
 OR (oid=%d AND datname='%s' AND convert_to(coalesce(datacl::text,''),'UTF8')=decode('%x','hex')));
 SET LOCAL ROLE "%s";
 `, p.Live, scratch, p.Copy, p.Live, scratch, p.Copy, a.Name, left, p.Copy, liveACL, right, p.Live, copyACL, a.Name)
	revoked := map[string]bool{}
	for _, g := range info.Grants {
		if !Login(plan.PostgresEngine, a.Name, g.Role) || !slices.Contains(pgPrivileges, g.Right) || g.Grantable || !g.Owned {
			return refuse.Denied
		}
		if !revoked[g.Role] {
			query += fmt.Sprintf(`REVOKE ALL ON DATABASE "%s" FROM "%s";`, p.Copy, g.Role)
			revoked[g.Role] = true
		}
		query += fmt.Sprintf(`GRANT %s ON DATABASE "%s" TO "%s";`, g.Right, p.Live, g.Role)
	}
	return pgMaintenance(ctx, query+"COMMIT;", nil)
}
