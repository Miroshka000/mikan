package account

import (
	"context"
	"time"

	"mikan/internal/panel/model"
	"mikan/internal/panel/store/db"
)

// AccountDevice is a device bound to a subscription. What tells whose it is (its name, model, system
// and app) is for a grant of devices:read with pii alone (spec.FieldParts); the id the app sent and
// the address are in no answer.
type AccountDevice struct {
	ID         int64     `json:"id"`
	Name       string    `json:"name" doc:"Своё имя устройства; пусто — есть только имя от приложения: модель, система"`
	Model      string    `json:"model"`
	OS         string    `json:"os"`
	OSVersion  string    `json:"os_version"`
	App        string    `json:"app"`
	Shared     bool      `json:"shared" doc:"Общее место приложений, которые не сообщают своего id"`
	Traffic    int64     `json:"traffic" doc:"Байты в обе стороны с тех пор, как устройство привязано"`
	LastSeenAt time.Time `json:"last_seen_at"`
}

// Devices are the devices bound to the subscriptions ids, by the subscription, in one query.
func Devices(ctx context.Context, q *db.Queries, ids []int64) (map[int64][]AccountDevice, error) {
	rows, err := q.ListAccountDevices(ctx, ids)
	if err != nil {
		return nil, err
	}
	out := map[int64][]AccountDevice{}
	for _, d := range rows {
		out[d.UserID] = append(out[d.UserID], AccountDevice{ID: d.ID, Name: d.Name, Model: d.Model, OS: d.Os, OSVersion: d.OsVersion, App: d.App,
			Shared: d.Shared, Traffic: d.Traffic, LastSeenAt: model.Time(d.LastSeen)})
	}
	return out, nil
}
