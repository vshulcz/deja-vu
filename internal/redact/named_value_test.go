package redact

import (
	"strings"
	"testing"
)

// A secret whose name stands in another field, or in the tag around it. No
// rule saw a key word in front of the value.
func TestNamedValuesAreMasked(t *testing.T) {
	for _, tc := range []struct{ name, text, want string }{
		{"kubernetes env", "env:\n  - name: DB_PASSWORD\n    value: hunter2-Prod\n  - name: PORT\n    value: \"8080\"",
			"env:\n  - name: DB_PASSWORD\n    value: [redacted:credential]\n  - name: PORT\n    value: \"8080\""},
		{"kubernetes env, quoted", "- name: \"DB_PASSWORD\"\r\n  value: 'hunter2'", "- name: \"DB_PASSWORD\"\r\n  value: '[redacted:credential]'"},
		{"json", `[{"name": "SMTP_PASS", "value": "hunter2"},{"name": "HOST", "value": "db"}]`,
			`[{"name": "SMTP_PASS", "value": "[redacted:credential]"},{"name": "HOST", "value": "db"}]`},
		{"json on lines", "{\n  \"Name\": \"API_KEY\",\n  \"Value\": \"k3y-Prod-99\"\n}", "{\n  \"Name\": \"API_KEY\",\n  \"Value\": \"[redacted:credential]\"\n}"},
		{"escaped json", `"[{\"key\":\"password\",\"value\":\"hunter2\"}]"`, `"[{\"key\":\"password\",\"value\":\"[redacted:credential]\"}]"`},
		{"escaped yaml", `"- name: DB_PASSWORD\n  value: \"hunter2\"\n"`, `"- name: DB_PASSWORD\n  value: \"[redacted:credential]\"\n"`},
		{"flow yaml", "{name: db.password, value: hunter2}", "{name: db.password, value: [redacted:credential]}"},
		{"aws ssm", `{"Parameter": {"Name": "/prod/db/password", "Type": "SecureString", "Value": "hunter2", "Version": 1}}`,
			`{"Parameter": {"Name": "/prod/db/password", "Type": "SecureString", "Value": "[redacted:credential]", "Version": 1}}`},
		{"cloudformation", "--parameters ParameterKey=DbPassword,ParameterValue=hunter2 ParameterKey=Env,ParameterValue=prod",
			"--parameters ParameterKey=DbPassword,ParameterValue=[redacted:credential] ParameterKey=Env,ParameterValue=prod"},
		{"cloudformation json", `{"ParameterKey": "DbPassword", "ParameterValue": "hunter2"}`, `{"ParameterKey": "DbPassword", "ParameterValue": "[redacted:credential]"}`},
		{"spring", `<property name="password" value="hunter2"/>`, `<property name="password" value="[redacted:credential]"/>`},
		{"nuget", `<add key="ClearTextPassword" value="hunter2" />`, `<add key="ClearTextPassword" value="[redacted:credential]" />`},
		{"form", `<input name="csrf_token" type="hidden" value="tok-31337-abc">`, `<input name="csrf_token" type="hidden" value="[redacted:credential]">`},
		{"passphrase with spaces", `{"name": "GPG_PASSPHRASE", "value": "blue horse 42 lamp"}`, `{"name": "GPG_PASSPHRASE", "value": "[redacted:credential]"}`},
		{"maven", "<server><id>x</id><password>hunter2</password></server>", "<server><id>x</id><password>[redacted:credential]</password></server>"},
		{"maven property", "<gpg.passphrase>hunter2</gpg.passphrase>", "<gpg.passphrase>[redacted:credential]</gpg.passphrase>"},
		{"soap", `<wsse:Password Type="x#PasswordText">hunter2</wsse:Password>`, `<wsse:Password Type="x#PasswordText">[redacted:credential]</wsse:Password>`},
		{"xml token", "<apiToken>11aa22bb33</apiToken>", "<apiToken>[redacted:credential]</apiToken>"},
		{"hadoop", "<name>javax.jdo.option.ConnectionPassword</name>\n  <value>hunter2</value>", "<name>javax.jdo.option.ConnectionPassword</name>\n  <value>[redacted:credential]</value>"},
		{"plist", "<key>password</key>\n<string>hunter2</string>", "<key>password</key>\n<string>[redacted:credential]</string>"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, counts := Text(tc.text)
			if got != tc.want {
				t.Errorf("got  %q\nwant %q", got, tc.want)
			}
			if counts["credential"] != 1 {
				t.Errorf("counted %v", counts)
			}
			if again, _ := Text(got); again != got {
				t.Errorf("a second pass changed %q -> %q", got, again)
			}
		})
	}
}

func TestNamedValuesThatAreNotSecretsStay(t *testing.T) {
	for _, text := range []string{
		"- name: DB_PASSWORD\n  valueFrom:\n    secretKeyRef:\n      name: app-db\n      key: password\n- name: HOST\n  value: db.internal",
		"- name: DB_PASSWORD\n  value: $(DB_PASSWORD)",
		"- name: DB_PASSWORD\n  value: ${DB_PASSWORD}",
		"- name: DB_PASSWORD\n  value: \"\"\n- name: HOST\n  value: db",
		"- name: DB_PASSWORD\n  value: {{ .Values.password }}",
		"set_sensitive {\n  name  = \"auth.password\"\n  value = var.db_password\n}",
		`{"name": "password", "value": null}`,
		`{"name": "password", "value": true, "touched": false}`,
		`{"name": "max_tokens", "value": "4096"}`,
		`{"name": "token", "value": "identifier"}`,
		`{"name": "token", "value": "next-token"}`,
		`{"name": "PWD", "value": "/home/dev/app"}`,
		`{"name": "password_policy", "value": "strict-2026"}`,
		`<input name="password" value={password} onChange={onChange} />`,
		"<password>${env.NEXUS_PASSWORD}</password>",
		"<password>{COQLCE6DU6GtcS5P=}</password>",
		"<Password>Forgot your password?</Password>",
		"<token>identifier</token>",
		"<secret></secret><password/>",
		"<tokens>1000000 tokens</tokens>",
		"<key>CFBundleName</key><string>Example 2026</string>",
		"the token name: value pairs are sorted",
	} {
		if got, _ := Text(text); got != text {
			t.Errorf("redacted %q -> %q", text, got)
		}
	}
}

func TestNamedValuesOnlyUnderTheirKind(t *testing.T) {
	const text = "<password>hunter2</password>"
	if got, _ := TextKinds(text, map[string]bool{"jwt": true}); got != text {
		t.Errorf("redacted as another kind: %q", got)
	}
	if got, _ := Text(strings.ToUpper(text)); strings.Contains(got, "HUNTER2") {
		t.Errorf("the value survived: %q", got)
	}
}
