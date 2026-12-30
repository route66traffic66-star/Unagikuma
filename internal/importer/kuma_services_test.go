package importer

import (
	"encoding/json"
	"net"
	"strconv"
	"strings"
	"testing"

	"github.com/githubflyideas/unagikuma/internal/config"
)

// The monitors of one service each keep what Uptime Kuma asked, and every
// password goes into a secret: want is what the record must hold, none
// what it must not.
func TestKumaServices(t *testing.T) {
	for _, c := range []struct {
		name   string
		m      string // the monitor's JSON, without its name
		typ    string // "" when it must be left out, with a reason
		target string
		want   map[string]string
		pass   string // the secret kept
		paused bool
		why    string
	}{
		{"mqtt", `"type":"mqtt","hostname":"mqtts://b.example","port":8883,"mqttUsername":"u","mqttPassword":"PW","mqttTopic":"sensors/1","mqttSuccessMessage":"online"`, "MQTT", "b.example:8883", map[string]string{"user": "u", "tls": "yes", "topic": "sensors/1", "keyword": "online"}, "PW", false, ""},
		{"mqtt json", `"type":"mqtt","hostname":"b.example","port":1883,"mqttTopic":"s/+","mqttCheckType":"json-query","mqttSuccessMessage":"x","jsonPath":"$.t","jsonPathOperator":"<","expectedValue":"30"`, "MQTT", "b.example:1883", map[string]string{"topic": "s/+", "json-path": "$.t", "json-expect-num": "<30"}, "", false, ""},
		{"mqtt ws", `"type":"mqtt","hostname":"wss://b.example","port":443`, "", "", nil, "", false, "wss://"},
		{"steam", `"type":"steam","hostname":"g.example","port":27015`, "STEAM", "g.example:27015", nil, "", false, ""},
		{"minecraft", `"type":"gamedig","game":"minecraft","hostname":"g.example","port":25565`, "MINECRAFT", "g.example:25565", nil, "", false, ""},
		{"another game", `"type":"gamedig","game":"quake3","hostname":"g.example","port":27960`, "", "", nil, "", false, "quake3"},
		{"smtp tls", `"type":"smtp","hostname":"m.example","port":465,"smtpSecurity":"secure"`, "SMTP", "m.example:465", map[string]string{"tls": "yes"}, "", false, ""},
		{"radius", `"type":"radius","hostname":"r.example","radiusSecret":"PW"`, "RADIUS", "r.example", nil, "PW", true, "does not log in"},
		{"radius no secret", `"type":"radius","hostname":"r.example"`, "", "", nil, "", false, "shared secret"},
		{"tailscale", `"type":"tailscale-ping","hostname":"node1"`, "TAILSCALE", "node1", nil, "", false, "tailscale"},
		{"manual down", `"type":"manual","manual_status":0`, "MANUAL", "", map[string]string{"status": "down"}, "", false, ""},
		{"system service", `"type":"system-service","system_service_name":"nginx"`, "SERVICE", "nginx", nil, "", false, "service manager"},

		{"mongodb", `"type":"mongodb","databaseConnectionString":"mongodb://mon:P%40W@m1.example:27018/shop?authSource=users&tls=true","databaseQuery":"{\"ping\": 1}"`, "MONGODB", "m1.example:27018", map[string]string{"user": "mon", "auth-source": "users", "tls": "yes"}, "P@W", false, ""},
		{"mongodb set", `"type":"mongodb","databaseConnectionString":"mongodb://mon:PW@m1.example:27017,m2.example:27017/?replicaSet=rs0"`, "MONGODB", "m1.example:27017", map[string]string{"user": "mon"}, "PW", false, "first one"},
		{"mongodb command", `"type":"mongodb","databaseConnectionString":"mongodb://m1.example","databaseQuery":"{\"dbStats\":1}"`, "MONGODB", "m1.example", map[string]string{"command": `{"dbStats":1}`}, "", false, ""},
		{"mongodb command judged", `"type":"mongodb","databaseConnectionString":"mongodb://m1.example/shop","databaseQuery":"{\"dbStats\":1}","jsonPath":"$.ok","expectedValue":"1"`, "MONGODB", "m1.example", map[string]string{"command": `{"dbStats":1}`, "database": "shop", "json-path": "$.ok", "json-expect": "1"}, "", false, ""},
		{"mongodb command that writes", `"type":"mongodb","databaseConnectionString":"mongodb://m1.example","databaseQuery":"{\"insert\":\"t\",\"documents\":[{\"a\":1}]}"`, "MONGODB", "m1.example", nil, "", true, "only commands that read"},
		{"mongodb srv", `"type":"mongodb","databaseConnectionString":"mongodb+srv://mon:PW@c.example/"`, "", "", nil, "", false, "DNS"},

		{"sql server", `"type":"sqlserver","databaseConnectionString":"Server=db.example,1433;Database=shop;User Id=sa;Password='P;W=''1';Encrypt=true;TrustServerCertificate=Yes"`, "MSSQL", "db.example:1433", map[string]string{"user": "sa", "database": "shop"}, "P;W='1", false, ""},
		{"sql server verified", `"type":"sqlserver","databaseConnectionString":"data source=tcp:db.example;uid=sa;pwd=PW","databaseQuery":"SELECT count(*) FROM t"`, "MSSQL", "db.example", map[string]string{"user": "sa", "ssl": "yes"}, "PW", false, "query"},
		{"sql server instance", `"type":"sqlserver","databaseConnectionString":"Server=db.example\\SHOP;User Id=sa;Password=PW;Encrypt=false"`, "MSSQL", "db.example", map[string]string{"user": "sa"}, "PW", true, "instance SHOP"},
		{"sql server windows login", `"type":"sqlserver","databaseConnectionString":"Server=db.example;Integrated Security=true"`, "MSSQL", "db.example", nil, "", true, "Windows"},
		{"sql server nothing", `"type":"sqlserver","databaseConnectionString":"nonsense"`, "", "", nil, "", false, "no server"},

		{"kafka", `"type":"kafka-producer","kafkaProducerBrokers":["k1.example:9094","k2.example:9094"],"kafkaProducerTopic":"orders","kafkaProducerSsl":1,"kafkaProducerSaslOptions":{"mechanism":"scram-sha-512","username":"u","password":"PW"}`, "KAFKA", "k1.example:9094", map[string]string{"user": "u", "mechanism": "scram-sha-512", "topic": "orders", "tls": "yes", "cluster": "k2.example:9094"}, "PW", false, "reads it back"},
		{"kafka as text", `"type":"kafka-producer","kafkaProducerBrokers":"[\"k1.example:9092\"]","kafkaProducerTopic":"orders","kafkaProducerSaslOptions":"{\"mechanism\":\"None\"}"`, "KAFKA", "k1.example:9092", map[string]string{"topic": "orders", "roundtrip": "yes"}, "", false, "reads it back"},
		{"kafka message", `"type":"kafka-producer","kafkaProducerBrokers":["k1.example:9092"],"kafkaProducerTopic":"beat","kafkaProducerMessage":"{\"ok\":true}","kafkaProducerAllowAutoTopicCreation":true`, "KAFKA", "k1.example:9092", map[string]string{"topic": "beat", "roundtrip": "yes", "message": `{"ok":true}`}, "", false, "create the topic"},
		{"kafka aws", `"type":"kafka-producer","kafkaProducerBrokers":["k"],"kafkaProducerSaslOptions":{"mechanism":"aws"}`, "", "", nil, "", false, "aws"},
		{"rabbitmq", `"type":"rabbitmq","rabbitmqNodes":["https://r1.example:15672/","https://r2.example:15672/"],"rabbitmqUsername":"u","rabbitmqPassword":"PW"`, "HTTP", "https://r1.example:15672/api/health/checks/alarms/", nil, "u:PW", false, "first one"},
		{"websocket", `"type":"websocket-upgrade","url":"wss://w.example/live?x=1"`, "WEBSOCKET", "w.example:443", map[string]string{"tls": "yes", "path": "/live?x=1"}, "", false, ""},

		{"sql server judged", `"type":"sqlserver","databaseConnectionString":"server=db.example;uid=sa;pwd=PW;encrypt=false","databaseQuery":"SELECT count(*) FROM t;","conditions":[{"type":"expression","id":"1","andOr":"and","variable":"result","operator":"lt","value":"5"}]`, "MSSQL", "db.example", map[string]string{"user": "sa", "query": "SELECT count(*) FROM t;", "crit": ">=5"}, "PW", false, ""},
		{"mysql password of its own", `"type":"mysql","databaseConnectionString":"mysql://mon@db.example/app","radiusPassword":"PW"`, "MYSQL", "db.example:3306", map[string]string{"user": "mon", "database": "app"}, "PW", false, ""},
		{"mysql password twice", `"type":"mysql","databaseConnectionString":"mysql://mon:old@db.example/app","radiusPassword":"PW"`, "MYSQL", "db.example:3306", map[string]string{"user": "mon", "database": "app"}, "PW", false, ""},
		{"mysql query", `"type":"mysql","databaseConnectionString":"mysql://mon:PW@db.example/app","databaseQuery":"SHOW STATUS"`, "MYSQL", "db.example:3306", map[string]string{"user": "mon", "database": "app"}, "PW", false, "the query Uptime Kuma ran is not carried over"},
		{"postgres judged", `"type":"postgres","databaseConnectionString":"postgres://u:PW@db.example/app","databaseQuery":"select count(*) from jobs","conditions":"[{\"type\":\"expression\",\"variable\":\"result\",\"operator\":\"equals\",\"value\":\"0\"}]"`, "POSTGRES", "db.example:5432", map[string]string{"user": "u", "database": "app", "query": "select count(*) from jobs", "crit": "!=0"}, "PW", false, ""},
		{"postgres text", `"type":"postgres","databaseConnectionString":"postgres://u:PW@db.example/app","databaseQuery":"select state from jobs","conditions":[{"type":"expression","variable":"result","operator":"equals","value":"done"}]`, "POSTGRES", "db.example:5432", map[string]string{"user": "u", "database": "app"}, "PW", true, "result equals “done”"},
		{"postgres query that writes", `"type":"postgres","databaseConnectionString":"postgres://u:PW@db.example/app","databaseQuery":"delete from jobs returning 1","conditions":[{"type":"expression","variable":"result","operator":"equals","value":"1"}]`, "POSTGRES", "db.example:5432", map[string]string{"user": "u", "database": "app"}, "PW", true, "Its conditions"},
		{"dns record", `"type":"dns","hostname":"example.com","dns_resolve_server":"192.0.2.1","port":5353,"dns_resolve_type":"A","conditions":[{"type":"group","andOr":"and","children":[{"type":"expression","variable":"record","operator":"equals","value":"192.0.2.9"}]}]`, "DNS", "192.0.2.1:5353", map[string]string{"query": "example.com", "expect": "192.0.2.9"}, "", false, ""},
		{"dns text", `"type":"dns","hostname":"example.com","dns_resolve_server":"192.0.2.1","dns_resolve_type":"TXT","conditions":[{"type":"expression","variable":"record","operator":"contains","value":"v=spf1"}]`, "DNS", "192.0.2.1", map[string]string{"query": "example.com", "qtype": "TXT", "expect": "v=spf1"}, "", false, ""},
		{"dns mail", `"type":"dns","hostname":"example.com","dns_resolve_server":"192.0.2.1","dns_resolve_type":"MX","conditions":[{"type":"expression","variable":"record","operator":"equals","value":"mx.example"}]`, "DNS", "192.0.2.1", map[string]string{"query": "example.com", "qtype": "MX", "expect": "mx.example"}, "", false, "must contain it"},
		{"dns several", `"type":"dns","hostname":"example.com","dns_resolve_server":"192.0.2.1","dns_resolve_type":"A","conditions":[{"type":"expression","andOr":"and","variable":"record","operator":"equals","value":"192.0.2.9"},{"type":"expression","andOr":"or","variable":"record","operator":"starts_with","value":"10."}]`, "DNS", "192.0.2.1", map[string]string{"query": "example.com"}, "", true, "record equals “192.0.2.9” or record starts with “10.”"},
		{"mqtt conditions", `"type":"mqtt","hostname":"b.example","mqttTopic":"t","mqttSuccessMessage":"on","conditions":[{"type":"expression","variable":"message","operator":"contains","value":"on"}]`, "MQTT", "b.example", map[string]string{"topic": "t", "keyword": "on"}, "", true, "message contains “on”"},
		{"snmp", `"type":"snmp","hostname":"s.example","port":161,"snmpOid":".1.3.6.1.2.1.1.3.0","snmpVersion":"2c","radiusPassword":"PW","jsonPathOperator":">=","expectedValue":"5"`, "SNMP", "s.example", map[string]string{"oid": "1.3.6.1.2.1.1.3.0", "expect-num": ">= 5"}, "PW", false, ""},
		{"snmp text", `"type":"snmp","hostname":"s.example","snmpOid":"1.3.6","jsonPathOperator":"==","expectedValue":"up"`, "SNMP", "s.example", map[string]string{"oid": "1.3.6", "expect": "up"}, "", false, ""},
		{"snmp contains", `"type":"snmp","hostname":"s.example","snmpOid":"1.3.6","jsonPathOperator":"contains","expectedValue":"up"`, "SNMP", "s.example", map[string]string{"oid": "1.3.6"}, "", true, "contains up"},
	} {
		t.Run(c.name, func(t *testing.T) {
			data := `{"version":"1.23.0","notificationList":[],"monitorList":[{"id":1,"name":"m1","interval":60,"active":true,` + c.m + `}]}`
			if !json.Valid([]byte(data)) {
				t.Fatal("the test's JSON is not valid")
			}
			res, err := Kuma([]byte(data), nil, Options{Now: testNow})
			if err != nil {
				t.Fatal(err)
			}
			noSecretsInText(t, res)
			it := res.Items[0]
			if !strings.Contains(it.Why+" "+it.Todo, c.why) || (c.why == "" && it.Why != "") {
				t.Errorf("the report says %q, want %q", it.Why, c.why)
			}
			if c.typ == "" {
				if it.Status != StatusLeftOut || it.Todo == "" {
					t.Errorf("status %v, todo %q", it.Status, it.Todo)
				}
				return
			}
			_, cfg := apply(t, soaLine, res)
			var m *config.Monitor
			for _, x := range cfg.Monitors {
				if x.Name == "m1" {
					m = x
				}
			}
			if m == nil {
				t.Fatalf("not imported: %s", it.Why)
			}
			target := m.Target
			if m.UDP != nil {
				target = net.JoinHostPort(m.UDP.Host, strconv.Itoa(m.UDP.Port))
			}
			if m.Written != c.typ || (target != c.target && !strings.HasPrefix(target, c.target+":")) {
				t.Errorf("%s %s, want %s %s", m.Written, target, c.typ, c.target)
			}
			for k, v := range c.want {
				if m.Opts[k] != v {
					t.Errorf("%s = %q, want %q (%v)", k, m.Opts[k], v, m.Opts)
				}
			}
			for _, k := range []string{"tls", "ssl", "database", "mechanism", "auth-source", "expect", "expect-num", "query", "crit"} {
				if c.want[k] == "" && m.Opts[k] != "" {
					t.Errorf("unexpected %s=%s", k, m.Opts[k])
				}
			}
			var kept []string
			for _, v := range res.Secrets {
				kept = append(kept, v)
			}
			if got := strings.Join(kept, "|"); got != c.pass {
				t.Errorf("secrets %q, want %q", got, c.pass)
			}
			if paused := strings.Contains(it.Why, "It was imported paused"); paused != c.paused {
				t.Errorf("kept paused %v, want %v", paused, c.paused)
			}
			// Imported again, it is found, not added a second time.
			again, err := Kuma([]byte(data), cfg, Options{Now: testNow})
			if err != nil || again.Monitors != 0 {
				t.Errorf("imported again: %d monitors, %v", again.Monitors, err)
			}
		})
	}
}

// Uptime Kuma names the kind of a body itself, unless a header of the
// monitor does.
func TestKumaContentType(t *testing.T) {
	for _, c := range []struct{ m, want string }{
		{`"body":"{}"`, "application/json"},
		{`"body":"{}","httpBodyEncoding":"json","headers":"{\"X-A\":\"1\"}"`, "application/json"},
		{`"body":"a=1","httpBodyEncoding":"form"`, "application/x-www-form-urlencoded"},
		{`"body":"<a/>","httpBodyEncoding":"xml"`, "text/xml; charset=utf-8"},
		{`"body":"{}","headers":"{\"CONTENT-type\":\"text/plain\"}"`, "text/plain"},
		{`"body":""`, ""},
	} {
		data := `{"version":"2.0","notificationList":[],"monitorList":[{"id":1,"name":"m1","type":"http","url":"https://a.example/","method":"POST","interval":60,` + c.m + `}]}`
		res, err := Kuma([]byte(data), nil, Options{Now: testNow})
		if err != nil {
			t.Fatal(err)
		}
		if got := optMap(recOf(res, "m1").Opts)["header.content-type"]; got != c.want {
			t.Errorf("%s: Content-Type %q, want %q", c.m, got, c.want)
		}
	}
}
