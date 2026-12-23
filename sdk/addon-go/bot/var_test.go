package bot

import (
	"encoding/json"
	"testing"

	"github.com/Miroshka000/mikan/sdk/addon-go/events"
)

func TestNotice(t *testing.T) {
	const wire = `{"type":"payment.paid","tg_id":5550123,"created":true,"later":1,
		"vars":{"tariff":"Месяц","amount":{"minor":19900,"currency":"RUB","exp":2},"later":{"a":1},"more":[1],"none":null}}`
	var n Notice
	if err := json.Unmarshal([]byte(wire), &n); err != nil {
		t.Fatal(err)
	}
	if n.TgID != 5550123 || n.User != nil || n.Created == nil || !*n.Created {
		t.Errorf("the notice is %+v", n)
	}
	for name, want := range map[string]string{"tariff": "Месяц", "later": `{"a":1}`, "more": "[1]", "none": ""} {
		if v := n.Vars[name]; v.Text != want || v.Money != nil {
			t.Errorf("%s is %+v, want %q", name, v, want)
		}
	}
	if m := n.Vars["amount"].Money; m == nil || *m != (events.Money{Minor: 19900, Currency: "RUB", Exp: 2}) {
		t.Errorf("the amount is %+v", m)
	}
}
