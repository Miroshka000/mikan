package api

import (
	"context"
	"database/sql"
	"slices"
	"strconv"
	"time"

	"mikan/internal/panel/domain"
	"mikan/internal/panel/store"
	"mikan/internal/panel/store/db"
)

type DeviceView struct {
	IP        string    `json:"ip"`
	FirstSeen time.Time `json:"first_seen"`
	LastSeen  time.Time `json:"last_seen"`
	Online    bool      `json:"online"`
}

type devicesOutput struct{ Body []DeviceView }

// BoundDeviceView is a device bound to a subscription, as the admin sees it.
type BoundDeviceView struct {
	ID          int64     `json:"id"`
	Name        string    `json:"name" doc:"Своё имя устройства от админа или подписчика; пусто — имя от приложения (модель, система)"`
	HWID        string    `json:"hwid" doc:"ID устройства от приложения; пусто — общее место приложений без ID. Аддонам — ручка hwid_…, своя у каждой установки: у одного устройства она всегда одна"`
	OS          string    `json:"os"`
	OSVersion   string    `json:"os_version"`
	Model       string    `json:"model"`
	App         string    `json:"app"`
	LastIP      string    `json:"last_ip"`
	Online      bool      `json:"online"`
	CreatedAt   time.Time `json:"created_at"`
	LastSeen    time.Time `json:"last_seen"`
	TrafficUp   int64     `json:"traffic_up" doc:"Байты от устройства с тех пор, как оно привязано (до 0.5.0.5 не считались)"`
	TrafficDown int64     `json:"traffic_down" doc:"Байты к устройству с тех пор, как оно привязано"`
}

type boundDevicesOutput struct{ Body []BoundDeviceView }

type unbindInput struct {
	ID     int64 `path:"id" minimum:"1"`
	Device int64 `path:"device" minimum:"1"`
}

func (h *handlers) boundDevices(ctx context.Context, in *userIDInput) (*boundDevicesOutput, error) {
	if _, err := h.d.Users.Get(ctx, in.ID); err != nil {
		return nil, mapDomainErr(err)
	}
	devs, err := h.d.Store.Q.ListBoundDevices(ctx, in.ID)
	if err != nil {
		return nil, err
	}
	rows, err := h.d.Store.Q.ListBoundDeviceSlots(ctx, in.ID)
	if err != nil {
		return nil, err
	}
	name := make(map[int64]string, len(rows))
	for _, r := range rows {
		name[r.DeviceID] = r.SlotName
	}
	used, err := h.d.Store.Q.ListBoundDeviceTraffic(ctx, in.ID)
	if err != nil {
		return nil, err
	}
	traffic := make(map[int64]db.ListBoundDeviceTrafficRow, len(used))
	for _, t := range used {
		traffic[t.DeviceID] = t
	}
	hwids := make([]string, len(devs))
	for i, d := range devs {
		hwids[i] = d.Hwid
	}
	shown, err := h.shownHWIDs(ctx, hwids)
	if err != nil {
		return nil, err
	}
	env := userEnv{online: h.online()}
	out := &boundDevicesOutput{Body: []BoundDeviceView{}}
	for _, d := range devs {
		out.Body = append(out.Body, BoundDeviceView{ID: d.ID, Name: d.Name, HWID: shown[d.Hwid], OS: d.Os, OSVersion: d.OsVersion, Model: d.Model, App: d.App, LastIP: d.LastIp,
			Online: len(env.liveIPs([]string{name[d.ID]})) > 0, CreatedAt: store.Time(d.CreatedAt), LastSeen: store.Time(d.LastSeen),
			TrafficUp: traffic[d.ID].Up, TrafficDown: traffic[d.ID].Down})
	}
	return out, nil
}

func (h *handlers) unbindDevice(ctx context.Context, in *unbindInput) (*struct{}, error) {
	if err := h.d.Devices.Unbind(ctx, in.ID, in.Device, false); err != nil {
		return nil, mapDomainErr(err)
	}
	h.audit(ctx, sessionOf(ctx).AdminID, "user.unbind_device", "user", strconv.FormatInt(in.ID, 10), map[string]any{"device": in.Device})
	return nil, nil
}

type renameDeviceInput struct {
	ID     int64 `path:"id" minimum:"1"`
	Device int64 `path:"device" minimum:"1"`
	Body   struct {
		Name string `json:"name" maxLength:"40" doc:"Своё имя устройства, до 40 символов одной строкой; пустое — вернуть имя от приложения"`
	}
}

type renameDeviceOutput struct {
	Body struct {
		Name string `json:"name" doc:"Имя, как оно сохранено: без пробелов по краям"`
	}
}

func (h *handlers) renameDevice(ctx context.Context, in *renameDeviceInput) (*renameDeviceOutput, error) {
	if err := addonShownName(ctx, "name", in.Body.Name, ""); err != nil {
		return nil, err
	}
	name, err := h.d.Devices.Rename(ctx, in.ID, in.Device, in.Body.Name)
	if err != nil {
		return nil, mapDomainErr(err)
	}
	h.audit(ctx, sessionOf(ctx).AdminID, "user.rename_device", "user", strconv.FormatInt(in.ID, 10), map[string]any{"device": in.Device, "name": name})
	out := &renameDeviceOutput{}
	out.Body.Name = name
	return out, nil
}

// DeviceBanView is a device banned from a subscription.
type DeviceBanView struct {
	ID       int64     `json:"id"`
	HWID     string    `json:"hwid" doc:"ID устройства, которому закрыта привязка. Аддонам — ручка hwid_…, своя у каждой установки: у одного устройства она всегда одна"`
	Label    string    `json:"label" doc:"Как устройство называлось, когда его заблокировали; пусто — приложение ничего о себе не сообщило"`
	Admin    string    `json:"admin" doc:"Кто заблокировал; пусто — ключ API или удалённый админ"`
	BannedAt time.Time `json:"banned_at"`
	// Until is set for a device the subscriber unbound: it may bind again from then.
	Until *time.Time `json:"until,omitempty" doc:"Подписчик сам отвязал устройство: оно сможет привязаться снова с этого момента; пусто — заблокировано админом навсегда"`
	// Forever: the subscriber unbound it, and it comes back only when the admin lets it.
	Forever bool `json:"forever,omitempty" doc:"Подписчик отвязал устройство, а вернуть его может только админ (until не показывается)"`
}

type deviceBanOutput struct{ Body DeviceBanView }

type deviceBansOutput struct{ Body []DeviceBanView }

type unbanInput struct {
	ID  int64 `path:"id" minimum:"1"`
	Ban int64 `path:"ban" minimum:"1"`
}

func (h *handlers) banDevice(ctx context.Context, in *unbindInput) (*deviceBanOutput, error) {
	admin := sessionOf(ctx).AdminID
	b, err := h.d.Devices.Ban(ctx, in.ID, in.Device, admin)
	if err != nil {
		return nil, mapDomainErr(err)
	}
	h.audit(ctx, admin, "user.ban_device", "user", strconv.FormatInt(in.ID, 10), map[string]any{"device": in.Device, "ban": b.ID, "label": b.Label})
	shown, err := h.shownHWIDs(ctx, []string{b.Hwid})
	if err != nil {
		return nil, err
	}
	v := DeviceBanView{ID: b.ID, HWID: shown[b.Hwid], Label: b.Label, BannedAt: store.Time(b.BannedAt)}
	if b.AdminID.Valid {
		if a, err := h.d.Store.Q.GetAdmin(ctx, b.AdminID.Int64); err == nil {
			v.Admin = a.Username
		}
	}
	return &deviceBanOutput{Body: v}, nil
}

func (h *handlers) deviceBans(ctx context.Context, in *userIDInput) (*deviceBansOutput, error) {
	if _, err := h.d.Users.Get(ctx, in.ID); err != nil {
		return nil, mapDomainErr(err)
	}
	rows, err := h.d.Store.Q.ListDeviceBans(ctx, db.ListDeviceBansParams{UserID: in.ID, Until: sql.NullInt64{Int64: h.d.Now().Unix(), Valid: true}})
	if err != nil {
		return nil, err
	}
	hwids := make([]string, len(rows))
	for i, r := range rows {
		hwids[i] = r.Hwid
	}
	shown, err := h.shownHWIDs(ctx, hwids)
	if err != nil {
		return nil, err
	}
	out := &deviceBansOutput{Body: make([]DeviceBanView, 0, len(rows))}
	for _, r := range rows {
		v := DeviceBanView{ID: r.ID, HWID: shown[r.Hwid], Label: r.Label, Admin: r.AdminName, BannedAt: store.Time(r.BannedAt)}
		if r.Until.Valid {
			t := store.Time(r.Until.Int64)
			if domain.Forever(t) {
				v.Forever = true
			} else {
				v.Until = &t
			}
		}
		out.Body = append(out.Body, v)
	}
	return out, nil
}

func (h *handlers) unbanDevice(ctx context.Context, in *unbanInput) (*struct{}, error) {
	b, err := h.d.Devices.Unban(ctx, in.ID, in.Ban)
	if err != nil {
		return nil, mapDomainErr(err)
	}
	h.audit(ctx, sessionOf(ctx).AdminID, "user.unban_device", "user", strconv.FormatInt(in.ID, 10), map[string]any{"ban": b.ID, "label": b.Label})
	return nil, nil
}

func (h *handlers) userDevices(ctx context.Context, in *userIDInput) (*devicesOutput, error) {
	if _, err := h.d.Users.Get(ctx, in.ID); err != nil {
		return nil, mapDomainErr(err)
	}
	rows, err := h.d.Store.Q.ListUserDevices(ctx, in.ID)
	if err != nil {
		return nil, err
	}
	slots, err := h.d.Store.Q.ListUserSlots(ctx, in.ID)
	if err != nil {
		return nil, err
	}
	live := userEnv{online: h.online()}.liveIPs(slots)
	out := &devicesOutput{Body: []DeviceView{}}
	for _, d := range rows {
		out.Body = append(out.Body, DeviceView{IP: d.Ip, FirstSeen: store.Time(d.FirstSeen), LastSeen: store.Time(d.LastSeen), Online: slices.Contains(live, d.Ip)})
	}
	return out, nil
}
