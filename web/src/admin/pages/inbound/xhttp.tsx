import { TriangleAlert } from "lucide-react";
import type { Schemas } from "../../../api/client";
import { Field, Segmented } from "../../../components/ui";
import { SwitchRow } from "../../../components/switch";
import { t } from "../../../i18n";
import { Select } from "../../../components/select";
import { defaultDataKey, namedPlacement, strongTuning, token, withClientDataPlacement, withDataPlacement, withObfs, withUploadMethod } from "./xhttp-model";

export type XHTTP = Schemas["XHTTPTuning"];

export const XHTTP_DEFAULT: XHTTP = {
  mode: "",
  x_padding_bytes: "",
  x_padding_obfs_mode: false,
  x_padding_placement: "",
  x_padding_key: "",
  x_padding_header: "",
  x_padding_method: "",
  uplink_http_method: "",
  uplink_chunk_size: "",
  sc_max_each_post_bytes: "",
  xmux_max_concurrency: "",
  xmux_max_connections: "",
  xmux_c_max_reuse_times: "",
  xmux_h_max_request_times: "",
  xmux_h_max_reusable_secs: "",
  sc_min_posts_interval_ms: "",
  session_placement: "",
  session_key: "",
  seq_placement: "",
  seq_key: "",
  uplink_data_placement: "",
  uplink_data_key: "",
  sc_stream_up_server_secs: "",
  sc_max_buffered_posts: "",
  no_sse_header: false,
  session_table: "",
  session_length: "",
  client_uplink_http_method: "",
  client_uplink_data_placement: "",
  client_uplink_data_key: "",
  client_uplink_chunk_size: "",
};

/** The names both cores use when a placement has no key of its own. */
const KEY_HINT = { header: "X-Session", cookie: "x_session", query: "x_session" } as const;
const SEQ_KEY_HINT = { header: "X-Seq", cookie: "x_seq", query: "x_seq" } as const;
const SESSION_TABLES = ["hex", "base36", "Base62", "number", "alphabet", "Alphabet", "HEX", "BASE36", "ALPHABET"];

type Preset = "standard" | "noise" | "max";

// Ready sets: what most admins want without reading the Xray docs. "max" changes how the
// requests look on the wire, so older apps lose the inbound: the form says so.
function preset(p: Preset): XHTTP {
  switch (p) {
    case "noise":
      return { ...XHTTP_DEFAULT, x_padding_bytes: "500-3000", xmux_max_concurrency: "8-16", xmux_h_max_reusable_secs: "900-1800" };
    case "max":
      return {
        ...XHTTP_DEFAULT,
        x_padding_bytes: "1000-4000",
        x_padding_obfs_mode: true,
        x_padding_placement: "cookie",
        x_padding_key: token(),
        x_padding_method: "tokenish",
        uplink_http_method: "PUT",
        xmux_max_concurrency: "4-8",
        xmux_h_max_reusable_secs: "600-1200",
      };
    default:
      return { ...XHTTP_DEFAULT };
  }
}

function presetOf(x: XHTTP): Preset | "own" {
  const same = (a: XHTTP, b: XHTTP) => (Object.keys(a) as (keyof XHTTP)[]).every((k) => k === "x_padding_key" || a[k] === b[k]);
  if (same(x, XHTTP_DEFAULT)) return "standard";
  if (same(x, preset("noise"))) return "noise";
  if (same(x, preset("max"))) return "max";
  return "own";
}

/** The tab's form: the tuning and its setter, which every group of its fields edits alike. */
type TuningProps = { value: XHTTP; onChange: (x: XHTTP) => void };

/** The XHTTP tab: the server's settings, which reach the apps, and the apps' own reuse of
 * connections. An empty field is the core's default. */
export function XhttpTuning({ value, onChange, error }: TuningProps & { error?: string }) {
  const current = presetOf(value);
  return (
    <div className="flex flex-col gap-1">
      <p className="mb-2 text-[13px] text-[var(--ink-500)]">{t("inbounds.xhttp.intro")}</p>
      <Field label={t("inbounds.xhttp.preset")}>
        <div className="flex flex-wrap gap-2" role="group" aria-label={t("inbounds.xhttp.preset")}>
          {(["standard", "noise", "max"] as Preset[]).map((p) => (
            <button key={p} type="button" className="chip-btn" aria-pressed={current === p} onClick={() => onChange(preset(p))}>
              {t(`inbounds.xhttp.presets.${p}`)}
            </button>
          ))}
          {current === "own" ? <span className="self-center text-xs text-[var(--ink-500)]">{t("inbounds.xhttp.presets.own")}</span> : null}
        </div>
      </Field>
      {strongTuning(value) ? (
        <div className="mb-3 flex items-start gap-2 rounded-xl border border-[var(--hairline)] bg-[var(--honey-50)] p-3 text-xs text-[var(--honey-600)]" role="note">
          <TriangleAlert size={16} className="mt-px shrink-0" aria-hidden />
          <span>{t("inbounds.xhttp.strongWarn")}</span>
        </div>
      ) : null}
      {error ? (
        <p className="mb-3 text-xs text-[var(--berry-600)]" role="alert">
          {error}
        </p>
      ) : null}

      <Field label={t("inbounds.xhttp.mode")} hint={t("inbounds.xhttp.modeHint")}>
        <Segmented
          label={t("inbounds.xhttp.mode")}
          value={value.mode || "default"}
          onChange={(v) => onChange({ ...value, mode: v === "default" ? "" : v })}
          options={[
            { value: "default", label: t("inbounds.xhttp.byDefault") },
            { value: "stream-one", label: "stream-one" },
            { value: "stream-up", label: "stream-up" },
            { value: "packet-up", label: "packet-up" },
          ]}
        />
      </Field>

      <PaddingFields value={value} onChange={onChange} />
      <UploadFields value={value} onChange={onChange} />
      <ClientUploadFields value={value} onChange={onChange} />
      <SessionFields value={value} onChange={onChange} />
      <ServerFields value={value} onChange={onChange} />
      <ReuseFields value={value} onChange={onChange} />
    </div>
  );
}

/** The padding: its size and, obfuscated, where it goes, how it is filled, its key and its header. */
function PaddingFields(p: TuningProps) {
  const { value, onChange } = p;
  const set = setterOf(p);
  return (
    <>
      <h3 className="mt-3 mb-1 text-[13px] font-semibold">{t("inbounds.xhttp.padding")}</h3>
      <TuningField {...p} field="x_padding_bytes" placeholder="100-1000" label={t("inbounds.xhttp.paddingBytes")} hint={t("inbounds.xhttp.rangeHint")} />
      <SwitchRow
        className="py-2"
        label={t("inbounds.xhttp.obfs")}
        sub={t("inbounds.xhttp.obfsHint")}
        checked={!!value.x_padding_obfs_mode}
        onChange={(v) => onChange(withObfs(value, v))}
      />
      {value.x_padding_obfs_mode ? (
        <div className="grid gap-x-3 sm:grid-cols-2">
          <Field label={t("inbounds.xhttp.placement")} htmlFor="x-placement">
            <Select id="x-placement" className="input" value={value.x_padding_placement} onChange={set("x_padding_placement")}>
              <option value="">{t("inbounds.xhttp.byDefault")}</option>
              <option value="cookie">cookie</option>
              <option value="header">header</option>
              <option value="query">query</option>
              <option value="queryInHeader">queryInHeader</option>
            </Select>
          </Field>
          <Field label={t("inbounds.xhttp.method")} htmlFor="x-method">
            <Select id="x-method" className="input" value={value.x_padding_method} onChange={set("x_padding_method")}>
              <option value="">{t("inbounds.xhttp.byDefault")}</option>
              <option value="repeat-x">repeat-x</option>
              <option value="tokenish">tokenish</option>
            </Select>
          </Field>
          <TuningField {...p} field="x_padding_key" placeholder="x_padding" label={t("inbounds.xhttp.key")} />
          <TuningField {...p} field="x_padding_header" placeholder="Referer" label={t("inbounds.xhttp.header")} />
        </div>
      ) : null}
    </>
  );
}

/** The server's upload: its method, its chunk and its largest request. */
function UploadFields(p: TuningProps) {
  const { value, onChange } = p;
  return (
    <>
      <h3 className="mt-3 mb-1 text-[13px] font-semibold">{t("inbounds.xhttp.upload")}</h3>
      <div className="grid gap-x-3 sm:grid-cols-3">
        <Field label={t("inbounds.xhttp.uplinkMethod")} htmlFor="x-uplink" hint={value.uplink_http_method === "GET" ? t("inbounds.xhttp.getHint") : undefined}>
          <Select
            id="x-uplink"
            className="input"
            value={value.uplink_http_method}
            onChange={(e) => onChange(withUploadMethod(value, "uplink_http_method", e.target.value as XHTTP["uplink_http_method"]))}
          >
            <option value="">POST</option>
            <option value="PUT">PUT</option>
            <option value="PATCH">PATCH</option>
            <option value="GET">GET</option>
          </Select>
        </Field>
        <TuningField {...p} field="uplink_chunk_size" placeholder="" label={t("inbounds.xhttp.chunk")} />
        <TuningField {...p} field="sc_max_each_post_bytes" placeholder="1000000" label={t("inbounds.xhttp.maxPost")} />
      </div>
    </>
  );
}

/** The apps' own upload over the server's: its method, where its data go and its chunk. */
function ClientUploadFields(p: TuningProps) {
  const { value, onChange } = p;
  return (
    <>
      <h3 className="mt-3 mb-1 text-[13px] font-semibold">{t("inbounds.xhttp.clientUpload")}</h3>
      <p className="mb-2 text-xs text-[var(--ink-500)]">{t("inbounds.xhttp.clientUploadHint")}</p>
      <div className="grid gap-x-3 sm:grid-cols-2">
        <Field
          label={t("inbounds.xhttp.uplinkMethod")}
          htmlFor="x-client-uplink"
          hint={value.client_uplink_http_method === "GET" ? t("inbounds.xhttp.getHint") : undefined}
        >
          <Select
            id="x-client-uplink"
            className="input"
            value={value.client_uplink_http_method ?? ""}
            onChange={(e) => onChange(withUploadMethod(value, "client_uplink_http_method", e.target.value as XHTTP["client_uplink_http_method"]))}
          >
            <option value="">{t("inbounds.xhttp.asServer")}</option>
            <option value="POST">POST</option>
            <option value="PUT">PUT</option>
            <option value="PATCH">PATCH</option>
            <option value="GET">GET</option>
          </Select>
        </Field>
        <Field label={t("inbounds.xhttp.dataPlace")} htmlFor="x-client-placement">
          <Select
            id="x-client-placement"
            className="input"
            value={value.client_uplink_data_placement ?? ""}
            onChange={(e) => onChange(withClientDataPlacement(value, e.target.value as XHTTP["client_uplink_data_placement"]))}
          >
            <option value="">{t("inbounds.xhttp.asServer")}</option>
            <option value="body">body</option>
            <option value="header">header</option>
            <option value="cookie">cookie</option>
          </Select>
        </Field>
        {namedPlacement(value.client_uplink_data_placement) ? (
          <TuningField {...p} field="client_uplink_data_key" placeholder={defaultDataKey(value.client_uplink_data_placement)} label={t("inbounds.xhttp.key")} hint={t("inbounds.xhttp.clientKeyHint")} numeric={false} />
        ) : null}
        <TuningField {...p} field="client_uplink_chunk_size" placeholder={value.uplink_chunk_size || ""} label={t("inbounds.xhttp.chunk")} hint={t("inbounds.xhttp.rangeHint")} />
      </div>
    </>
  );
}

/** Where requests carry the session id, the request number and the upload data, and how the apps make the session id. */
function SessionFields(p: TuningProps) {
  const { value, onChange } = p;
  const setData = (e: React.ChangeEvent<HTMLSelectElement>) => onChange(withDataPlacement(value, e.target.value as XHTTP["uplink_data_placement"]));
  return (
    <>
      <h3 className="mt-3 mb-1 text-[13px] font-semibold">{t("inbounds.xhttp.sessionGroup")}</h3>
      <p className="mb-2 text-xs text-[var(--ink-500)]">{t("inbounds.xhttp.sessionIntro")}</p>
      <div className="grid gap-x-3 sm:grid-cols-2">
        <PlacementField {...p} field="session_placement" label={t("inbounds.xhttp.sessionPlace")} />
        {value.session_placement && value.session_placement !== "path" ? (
          <TuningField {...p} field="session_key" placeholder={KEY_HINT[value.session_placement as keyof typeof KEY_HINT] ?? ""} label={t("inbounds.xhttp.key")} numeric={false} />
        ) : null}
        <PlacementField {...p} field="seq_placement" label={t("inbounds.xhttp.seqPlace")} />
        {value.seq_placement && value.seq_placement !== "path" ? (
          <TuningField {...p} field="seq_key" placeholder={SEQ_KEY_HINT[value.seq_placement as keyof typeof SEQ_KEY_HINT] ?? ""} label={t("inbounds.xhttp.key")} numeric={false} />
        ) : null}
        <Field label={t("inbounds.xhttp.dataPlace")} htmlFor="x-uplink_data_placement" hint={t("inbounds.xhttp.dataHint")}>
          <Select id="x-uplink_data_placement" className="input" value={value.uplink_data_placement ?? ""} onChange={setData}>
            <option value="">body</option>
            <option value="header">header</option>
            <option value="cookie">cookie</option>
            <option value="auto">auto</option>
          </Select>
        </Field>
        {namedPlacement(value.uplink_data_placement) ? (
          <TuningField {...p} field="uplink_data_key" placeholder={defaultDataKey(value.uplink_data_placement)} label={t("inbounds.xhttp.key")} numeric={false} />
        ) : null}
        <TuningField {...p} field="session_table" placeholder="hex" label={t("inbounds.xhttp.idTable")} hint={t("inbounds.xhttp.idTableHint")} numeric={false} list="x-session-tables" />
        {value.session_table ? <TuningField {...p} field="session_length" placeholder="16-32" label={t("inbounds.xhttp.idLength")} hint={t("inbounds.xhttp.idLengthHint")} /> : null}
      </div>
      <datalist id="x-session-tables">
        {SESSION_TABLES.map((n) => (
          <option key={n} value={n} />
        ))}
      </datalist>
    </>
  );
}

/** The server's padding of an open upload, its queue of uploads and the mark on its answers. */
function ServerFields(p: TuningProps) {
  const { value, onChange } = p;
  return (
    <>
      <h3 className="mt-3 mb-1 text-[13px] font-semibold">{t("inbounds.xhttp.serverGroup")}</h3>
      <div className="grid gap-x-3 sm:grid-cols-2">
        <TuningField {...p} field="sc_stream_up_server_secs" placeholder="20-80" label={t("inbounds.xhttp.serverSecs")} hint={t("inbounds.xhttp.serverSecsHint")} />
        <TuningField {...p} field="sc_max_buffered_posts" placeholder="30" label={t("inbounds.xhttp.bufferedPosts")} hint={t("inbounds.xhttp.bufferedPostsHint")} />
      </div>
      <SwitchRow className="py-2" label={t("inbounds.xhttp.noSse")} sub={t("inbounds.xhttp.noSseHint")} checked={!!value.no_sse_header} onChange={(v) => onChange({ ...value, no_sse_header: v })} />
    </>
  );
}

/** How the apps reuse their connections. */
function ReuseFields(p: TuningProps) {
  return (
    <>
      <h3 className="mt-3 mb-1 text-[13px] font-semibold">{t("inbounds.xhttp.reuse")}</h3>
      <p className="mb-2 text-xs text-[var(--ink-500)]">{t("inbounds.xhttp.reuseHint")}</p>
      <div className="grid gap-x-3 sm:grid-cols-2">
        <TuningField {...p} field="xmux_max_concurrency" placeholder="16-32" label={t("inbounds.xhttp.concurrency")} />
        <TuningField {...p} field="xmux_max_connections" placeholder="" label={t("inbounds.xhttp.connections")} hint={t("inbounds.xhttp.connectionsHint")} />
        <TuningField {...p} field="xmux_c_max_reuse_times" placeholder="" label={t("inbounds.xhttp.reuseTimes")} />
        <TuningField {...p} field="xmux_h_max_request_times" placeholder="600-900" label={t("inbounds.xhttp.requestTimes")} />
        <TuningField {...p} field="xmux_h_max_reusable_secs" placeholder="1800-3000" label={t("inbounds.xhttp.reusableSecs")} />
        <TuningField {...p} field="sc_min_posts_interval_ms" placeholder="30" label={t("inbounds.xhttp.postInterval")} />
      </div>
    </>
  );
}

/** A field of the tuning under the id x-<field>; numeric ones bring up the keyboard of digits. */
function TuningField({ value, onChange, field, placeholder, label, hint, numeric = true, list }: TuningProps & { field: keyof XHTTP; placeholder: string; label: string; hint?: string; numeric?: boolean; list?: string }) {
  return (
    <Field label={label} htmlFor={`x-${field}`} hint={hint}>
      <input
        id={`x-${field}`}
        className="input mono"
        value={(value[field] as string) ?? ""}
        onChange={setterOf({ value, onChange })(field)}
        placeholder={placeholder}
        inputMode={numeric ? "numeric" : undefined}
        list={list}
        autoComplete="off"
        spellCheck={false}
      />
    </Field>
  );
}

/** Where requests carry the session id or the request number: the path (empty), a query, a header or a cookie. */
function PlacementField({ value, onChange, field, label }: TuningProps & { field: "session_placement" | "seq_placement"; label: string }) {
  return (
    <Field label={label} htmlFor={`x-${field}`}>
      <Select id={`x-${field}`} className="input" value={value[field] ?? ""} onChange={setterOf({ value, onChange })(field)}>
        <option value="">path</option>
        <option value="query">query</option>
        <option value="header">header</option>
        <option value="cookie">cookie</option>
      </Select>
    </Field>
  );
}

/** The handler that writes a field's text or a list's pick under k. */
function setterOf({ value, onChange }: TuningProps) {
  return (k: keyof XHTTP) => (e: React.ChangeEvent<HTMLInputElement | HTMLSelectElement>) => onChange({ ...value, [k]: e.target.value });
}
