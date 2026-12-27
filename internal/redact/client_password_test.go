package redact

import (
	"strings"
	"testing"
)

// The password flags of database, directory, keychain and archive commands
// mean something else on other commands, so each needs its own.
func TestPasswordsOfClientCommandsAreMasked(t *testing.T) {
	for _, tc := range []struct{ line, secret string }{
		{"mongosh --host db -u admin -p MongoPass2026 --authenticationDatabase admin", "MongoPass2026"},
		{`mongodump --uri mongodb://db/app -u admin -p "MongoPass2026" --out dump`, "MongoPass2026"},
		{`{"command":"mongorestore -u admin -p \"MongoPass2026\" dump"}`, "MongoPass2026"},
		{"cqlsh -u cassandra -p Cassandra2026 10.0.0.5", "Cassandra2026"},
		{"cqlsh -u cassandra -p 20262027 10.0.0.5", "20262027"},
		{"python -m twine upload -u me -p PypiPass2026 dist/*", "PypiPass2026"},
		{"sqlcmd -S tcp:srv,1433 -U sa -P 'SqlPass2026' -Q 'select 1'", "SqlPass2026"},
		{"bcp app.dbo.users out users.dat -S srv -U sa -P SqlPass2026 -c", "SqlPass2026"},
		{"ipmitool -I lanplus -H 10.0.0.9 -U root -P IpmiPass2026 power status", "IpmiPass2026"},
		{"ldapsearch -x -H ldap://dc -D cn=admin,dc=x -w LdapPass2026 -b dc=x", "LdapPass2026"},
		{"ldapmodify -D cn=admin -w LdapPass2026 -f change.ldif", "LdapPass2026"},
		{"security add-generic-password -a me -s ci -w Keychain2026 -U", "Keychain2026"},
		{"redis-cli -h db -p 6380 --pass RedisPass2026 ping", "RedisPass2026"},
		{"7z a -pArchive2026 -mhe=on backup.7z dir", "Archive2026"},
		{`7za x -p"Archive2026" backup.7z`, "Archive2026"},
		{`mysql -u root -p"MysqlPass2026" app`, "MysqlPass2026"},
		{"mysqldump -u root -p'MysqlPass2026' app", "MysqlPass2026"},
		{`{"command":"mysql -u root -p\"MysqlPass2026\" app"}`, "MysqlPass2026"},
		{`{"command":"docker login -u me -p \"DockerPass2026\" reg.example"}`, "DockerPass2026"},
		{`{"command":"zip -P \"Archive2026\" a.zip b"}`, "Archive2026"},
		{`mysql -u root -p\$MysqlPass2026 app`, `\$MysqlPass2026`},
		{`docker login -u me -p \$DockerPass2026 reg.example`, `\$DockerPass2026`},
		{`sqlcmd -S srv -U sa -P Sql\Pass2026 -Q x`, `Sql\Pass2026`},
	} {
		got, counts := Text(tc.line)
		if strings.Contains(got, tc.secret) {
			t.Errorf("the value survived: %q -> %q", tc.line, got)
		}
		if counts["command-password"] != 1 {
			t.Errorf("counted %v for %q -> %q", counts, tc.line, got)
		}
		if want := strings.Replace(tc.line, tc.secret, "[redacted:command-password]", 1); got != want {
			t.Errorf("more than the value changed: %q -> %q", tc.line, got)
		}
		if again, _ := Text(got); again != got {
			t.Errorf("a second pass changed %q -> %q", got, again)
		}
	}
}

func TestClientCommandsWithoutAPasswordStay(t *testing.T) {
	for _, line := range []string{
		"docker run -d --name mongo -p 27017:27017 mongo:7",
		"docker run -d -p 27017:27017 mongo:7 && mkdir -p /srv/data2026",
		"docker exec mongosh-1 ls; ssh -p 2222 deploy2026@example.com",
		"docker run -d --name mongosh -p 27017:27017 mongo:7",
		`{"command":"docker login reg -p \"5000\""}`,
		"mongosh -u admin -p --authenticationDatabase admin",
		"mongosh -u admin -p $MONGO_PASSWORD",
		"mongosh -u admin -p prompts for the password",
		"cqlsh -u cassandra -p ${CASSANDRA_PASSWORD}",
		"sqlcmd -S srv -E -p 1 -Q 'select 1'",
		"ldapsearch -x -W -D cn=admin -p 1389 -b dc=x",
		"ldapsearch -x -D cn=admin -y /run/secrets/ldap",
		"security find-generic-password -s ci -w login.keychain-db",
		"security add-generic-password -a me -s ci -w",
		"redis-cli -h db -p 6380 ping",
		"7z x backup.7z -oout2026",
		"7z a -p backup.7z dir",
		`mysql -u root -p"$MYSQL_ROOT_PASSWORD" app`,
	} {
		if got, _ := Text(line); got != line {
			t.Errorf("an ordinary line was redacted: %q -> %q", line, got)
		}
	}
}
