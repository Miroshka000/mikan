// The page's look: palette, colours, font, corners, the background, and the own CSS.
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { Check, ImageUp } from "lucide-react";
import { useRef, useState } from "react";
import { api, errorText, unwrap } from "../../../../api/client";
import { qk } from "../../../../api/hooks";
import { foldedList, Mock, themeNames, ThemesToggle, useTilesPerRow } from "../../../../components/theme";
import { useToast } from "../../../../components/toast";
import { Button, Field, Segmented, Skeleton } from "../../../../components/ui";
import { t } from "../../../../i18n";
import { fieldErrors } from "../../../../lib/fields";
import { followsMode, MODE_PALETTES, THEMES } from "../../../../lib/themes";
import { Card, COLOR, imageProblem, imageURL, LIMITS, MAX_CSS, readBase64, type Asset, type Config, type Look, type SectionProps, type Set } from "./parts";

function ColorField({ id, label, value, onChange, error, hint, placeholder = "#F07A2E" }: { id: string; label: string; value: string; onChange: (v: string) => void; error?: string; hint?: string; placeholder?: string }) {
  const valid = COLOR.test(value.trim());
  return (
    <Field label={label} htmlFor={id} error={error ?? (value.trim() && !valid ? t("settings.page.colorInvalid") : undefined)} hint={hint}>
      <div className="flex items-center gap-2">
        <input
          type="color"
          className="h-11 w-11 shrink-0 cursor-pointer rounded-[var(--r-md)] border border-[var(--hairline)] bg-[var(--surface)] p-1"
          value={valid ? value.trim().toLowerCase() : "#f07a2e"}
          onChange={(e) => onChange(e.target.value.toUpperCase())}
          aria-label={t("settings.page.colorPick", { name: label })}
        />
        <input id={id} className="input mono max-w-[140px]" value={value} maxLength={7} placeholder={placeholder} autoComplete="off" spellCheck={false} onChange={(e) => onChange(e.target.value)} aria-invalid={!!error || (!!value.trim() && !valid)} />
      </div>
    </Field>
  );
}

/** A group's own page: the group's id, and accent, the panel's brand colour its page takes without one of its own. */
type LookGroup = { id: number; accent: string };

type SetLook = (patch: Partial<Look>) => void;

const FONTS: { id: Look["font"]; family: string }[] = [
  { id: "default", family: '"Unbounded Variable", "Onest Variable", system-ui, sans-serif' },
  { id: "onest", family: '"Onest Variable", system-ui, sans-serif' },
  { id: "system", family: 'system-ui, -apple-system, "Segoe UI", Roboto, sans-serif' },
  { id: "rounded", family: 'ui-rounded, "SF Pro Rounded", "Nunito", system-ui, sans-serif' },
];

/**
 * The page's look. group: the page is a group's own, whose brand colour and background image
 * may be its own: the colour left empty is the panel's (accent), and the image goes to the
 * group's (background is the group's own then).
 */
export function LookSection({ draft, setDraft, set, errors, accentMissing, background, group }: SectionProps & { accentMissing: boolean; background?: Asset; group?: LookGroup }) {
  const look = draft.config.look;
  const setLook = (patch: Partial<Look>) => set((c) => ({ ...c, look: { ...c.look, ...patch } }));
  return (
    <>
      <PaletteCard draft={draft} setDraft={setDraft} errors={errors} setLook={setLook} accentMissing={accentMissing} group={group} />

      <BackgroundCard look={look} setLook={setLook} errors={errors} background={background} group={group} />

      <TypeCard look={look} setLook={setLook} />
    </>
  );
}

/** The page's palette and its light/dark mode, and its accent: the palette's or the brand's colour. */
function PaletteCard({ draft, setDraft, errors, setLook, accentMissing, group }: Omit<SectionProps, "set"> & { setLook: SetLook; accentMissing: boolean; group?: LookGroup }) {
  const look = draft.config.look;
  return (
    <Card title={t("settings.page.theme")} sub={t("settings.page.themeSub")}>
      <PaletteTiles look={look} setLook={setLook} />
      {followsMode(look.palette) ? (
        <Field label={t("settings.page.mode")} hint={look.mode === "system" ? t("settings.page.modeSystemHint") : undefined}>
          <Segmented
            label={t("settings.page.mode")}
            value={look.mode}
            onChange={(mode) => setLook({ mode })}
            options={[
              { value: "light", label: t("settings.page.modeLight") },
              { value: "dark", label: t("settings.page.modeDark") },
              { value: "system", label: t("settings.page.modeSystem") },
            ]}
          />
        </Field>
      ) : null}
      <Field label={t("settings.page.accent")} hint={t("settings.page.accentHint")}>
        <Segmented
          label={t("settings.page.accent")}
          value={look.accent}
          onChange={(accent) => {
            setLook({ accent });
            // The brand's colour starts as the palette's, not as an empty field to fill; a
            // group's page starts from the panel's when the panel has one.
            if (accent === "brand" && !COLOR.test(draft.brand_accent.trim()) && !COLOR.test(group?.accent ?? "")) setDraft((d) => ({ ...d, brand_accent: "#F07A2E" }));
          }}
          options={[
            { value: "theme", label: t("settings.page.accentTheme") },
            { value: "brand", label: t("settings.page.accentBrand") },
          ]}
        />
      </Field>
      {look.accent === "brand" ? (
        <ColorField
          id="sp-accent"
          label={t("settings.brandAccent")}
          value={draft.brand_accent}
          onChange={(brand_accent) => setDraft((d) => ({ ...d, brand_accent }))}
          error={errors.brand_accent ?? errors["config.look.accent"] ?? (accentMissing ? t("errors.api.color_required") : undefined)}
          hint={!group ? t("settings.page.brandAccentHint") : COLOR.test(group.accent) ? t("settings.page.groupAccentHint", { color: group.accent }) : t("settings.page.groupAccentNone")}
          placeholder={group && COLOR.test(group.accent) ? group.accent : undefined}
        />
      ) : null}
    </Card>
  );
}

/** The palettes to pick from, as tiles: a row of each list until all of them are asked for. */
function PaletteTiles({ look, setLook }: { look: Look; setLook: SetLook }) {
  const names = themeNames();
  const [themesOpen, setThemesOpen] = useState(false);
  const [themeRows, perRow] = useTilesPerRow();
  // The four that follow the page's light/dark mode, then every other panel theme as it is.
  const moded = MODE_PALETTES.map((id) => ({ id, label: names[id], theme: id === "mikan" && look.mode === "dark" ? ("midnight" as const) : id }));
  const fixed = THEMES.filter((id) => !followsMode(id) && id !== "midnight").map((id) => ({ id, label: names[id], theme: id }));
  return (
    <div ref={themeRows} role="radiogroup" aria-label={t("settings.page.theme")} className="mb-4 flex flex-col gap-4">
      {[
        { label: t("settings.page.themesModed"), list: moded },
        { label: t("settings.page.themesFixed"), list: fixed },
      ].map((g) => (
        <div key={g.label} role="group" aria-label={g.label}>
          <div className="theme-group-label">{g.label}</div>
          <div className="theme-tiles">
            {foldedList(g.list, look.palette, themesOpen, perRow).map((p) => (
              <button
                key={p.id}
                type="button"
                role="radio"
                aria-checked={look.palette === p.id}
                aria-label={p.theme === "midnight" ? names.midnight : p.label}
                className="theme-tile"
                onClick={() => setLook({ palette: p.id as Look["palette"] })}
              >
                <Mock theme={p.theme} />
                <span className="theme-tile-name">
                  <span>{p.theme === "midnight" ? names.midnight : p.label}</span>
                  {look.palette === p.id ? <Check size={14} aria-hidden /> : null}
                </span>
              </button>
            ))}
          </div>
        </div>
      ))}
      {themesOpen || fixed.length > perRow || moded.length > perRow ? (
        <ThemesToggle open={themesOpen} total={moded.length + fixed.length} onToggle={() => setThemesOpen((v) => !v)} />
      ) : null}
    </div>
  );
}

/** What shows behind the page's cards: the theme's own background, a colour, a gradient or an image. */
function BackgroundCard({ look, setLook, errors, background, group }: { look: Look; setLook: SetLook; errors: Record<string, string>; background?: Asset; group?: LookGroup }) {
  const bg = look.background;
  const setBg = (patch: Partial<Look["background"]>) => setLook({ background: { ...bg, ...patch } });
  return (
    <Card title={t("settings.page.background")} sub={t("settings.page.backgroundSub")}>
      <Field label={t("settings.page.backgroundKind")} error={errors["config.look.background.kind"]}>
        <Segmented
          label={t("settings.page.backgroundKind")}
          value={bg.kind}
          onChange={(kind) => {
            // A first colour or gradient starts from the theme's own background.
            const dark = look.mode === "dark";
            setBg({ kind, from: bg.from || (kind === "image" ? "" : dark ? "#0D1118" : "#FBF1E8"), to: bg.to || (kind === "gradient" ? (dark ? "#3A2418" : "#FFCBA6") : "") });
          }}
          options={[
            { value: "theme", label: t("settings.page.bgTheme") },
            { value: "solid", label: t("settings.page.bgSolid") },
            { value: "gradient", label: t("settings.page.bgGradient") },
            { value: "image", label: t("settings.page.bgImage") },
          ]}
        />
      </Field>
      {bg.kind === "solid" || bg.kind === "gradient" ? (
        <div className="grid gap-x-3 sm:grid-cols-2">
          <ColorField id="sp-bg-from" label={bg.kind === "solid" ? t("settings.page.bgColor") : t("settings.page.bgFrom")} value={bg.from} onChange={(from) => setBg({ from })} error={errors["config.look.background.from"]} />
          {bg.kind === "gradient" ? <ColorField id="sp-bg-to" label={t("settings.page.bgTo")} value={bg.to} onChange={(to) => setBg({ to })} error={errors["config.look.background.to"]} /> : null}
        </div>
      ) : null}
      {bg.kind === "gradient" ? (
        <Field label={t("settings.page.bgAngle", { n: bg.angle })} htmlFor="sp-bg-angle">
          <input id="sp-bg-angle" type="range" min={0} max={359} step={1} value={bg.angle} onChange={(e) => setBg({ angle: Number(e.target.value) })} className="w-full accent-[var(--mikan-500)]" />
        </Field>
      ) : null}
      {bg.kind === "image" ? (
        <>
          <ImageField name="background" asset={background} group={group?.id} label={t("settings.page.bgImage")} hint={group ? t("settings.page.groupBackgroundHint") : t("settings.page.bgImageHint")} />
          <Field label={t("settings.page.bgDim", { n: bg.dim })} htmlFor="sp-bg-dim" hint={t("settings.page.bgDimHint")}>
            <input id="sp-bg-dim" type="range" min={0} max={80} step={5} value={bg.dim} onChange={(e) => setBg({ dim: Number(e.target.value) })} className="w-full accent-[var(--mikan-500)]" />
          </Field>
        </>
      ) : null}
    </Card>
  );
}

/** The page's font and the shape of its cards. */
function TypeCard({ look, setLook }: { look: Look; setLook: SetLook }) {
  return (
    <Card title={t("settings.page.type")} sub={t("settings.page.typeSub")}>
      <Field label={t("settings.page.font")}>
        <div className="grid gap-2 sm:grid-cols-2" role="radiogroup" aria-label={t("settings.page.font")}>
          {FONTS.map((f) => (
            <button key={f.id} type="button" role="radio" aria-checked={look.font === f.id} className="opt" onClick={() => setLook({ font: f.id })}>
              <span className="text-[17px] leading-6 font-medium" style={{ fontFamily: f.family }}>
                {t("settings.page.fontSample")}
              </span>
              <span className="text-xs text-[var(--ink-500)]">{t(`settings.page.fonts.${f.id}`)}</span>
            </button>
          ))}
        </div>
      </Field>
      <div className="grid gap-x-6 sm:grid-cols-2">
        <Field label={t("settings.page.radius")}>
          <Segmented
            label={t("settings.page.radius")}
            value={look.radius}
            onChange={(radius) => setLook({ radius })}
            options={[
              { value: "small", label: t("settings.page.radiusSmall") },
              { value: "medium", label: t("settings.page.radiusMedium") },
              { value: "large", label: t("settings.page.radiusLarge") },
            ]}
          />
        </Field>
        <Field label={t("settings.page.cards")} hint={look.cards === "solid" ? t("settings.page.cardsSolidHint") : t("settings.page.cardsGlassHint")}>
          <Segmented
            label={t("settings.page.cards")}
            value={look.cards}
            onChange={(cards) => setLook({ cards })}
            options={[
              { value: "glass", label: t("settings.page.cardsGlass") },
              { value: "solid", label: t("settings.page.cardsSolid") },
            ]}
          />
        </Field>
      </div>
    </Card>
  );
}

/** An image of the page (the logo, the background): uploaded at once, sniffed by the server. */
/** An image of the page, uploaded as soon as it is picked: the panel's, or with group the group's own. */
export function ImageField({ name, asset, group, label, hint }: { name: "logo" | "background"; asset?: Asset; group?: number; label: string; hint: string }) {
  const qc = useQueryClient();
  const toast = useToast();
  const input = useRef<HTMLInputElement>(null);
  const [local, setLocal] = useState("");
  const page = group ? qk.groupPage(group) : qk.subPage;
  const upload = useMutation({
    mutationFn: async (file: File) => {
      const body = { data: await readBase64(file) };
      return group
        ? unwrap(api.PUT("/api/v1/groups/{id}/page/images/{name}", { params: { path: { id: group, name } }, body }))
        : unwrap(api.PUT("/api/v1/sub-page/images/{name}", { params: { path: { name } }, body }));
    },
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: page });
      toast.ok(t("settings.page.imageUploaded"));
    },
  });
  const remove = useMutation({
    mutationFn: () =>
      group ? unwrap(api.DELETE("/api/v1/groups/{id}/page/images/{name}", { params: { path: { id: group, name } } })) : unwrap(api.DELETE("/api/v1/sub-page/images/{name}", { params: { path: { name } } })),
    onSuccess: () => void qc.invalidateQueries({ queryKey: page }),
    onError: (e) => toast.error(errorText(e)),
  });
  const pick = (file?: File) => {
    setLocal("");
    upload.reset();
    if (!file) return;
    const problem = imageProblem(file, LIMITS[name]);
    if (problem) setLocal(problem);
    else upload.mutate(file);
  };
  const error = local || (upload.error ? (fieldErrors(upload.error).data ?? errorText(upload.error)) : "");
  const src = imageURL(asset);
  return (
    <div className="field">
      <span className="lbl">{label}</span>
      <div className="flex flex-wrap items-center gap-3">
        <span className="grid h-16 w-16 shrink-0 place-items-center overflow-hidden rounded-[14px] border border-dashed border-[var(--ink-300)] bg-[var(--surface-soft)]">
          {upload.isPending ? <Skeleton style={{ width: 64, height: 64, borderRadius: 0 }} /> : src ? <img src={src} alt="" className="h-full w-full object-cover" /> : <ImageUp size={20} className="text-[var(--ink-400)]" aria-hidden />}
        </span>
        <div className="flex flex-wrap gap-2">
          <Button size="sm" loading={upload.isPending} onClick={() => input.current?.click()}>
            {asset ? t("settings.page.imageReplace") : t("settings.page.imageUpload")}
          </Button>
          {asset ? (
            <Button size="sm" variant="ghost" loading={remove.isPending} onClick={() => remove.mutate()}>
              {t("settings.page.imageRemove")}
            </Button>
          ) : null}
        </div>
        <input
          ref={input}
          type="file"
          accept="image/png,image/jpeg,image/webp"
          className="sr-only"
          tabIndex={-1}
          aria-label={label}
          onChange={(e) => {
            pick(e.target.files?.[0]);
            e.target.value = "";
          }}
        />
      </div>
      {error ? (
        <span className="err" role="alert">
          {error}
        </span>
      ) : (
        <span className="hint">{hint}</span>
      )}
    </div>
  );
}

export function CSSSection({ config, set, error }: { config: Config; set: Set; error?: string }) {
  const size = new Blob([config.css]).size;
  return (
    <Card title={t("settings.page.css")} sub={t("settings.page.cssSub")}>
      <Field label={t("settings.page.cssField")} htmlFor="sp-css" hint={t("settings.page.cssHint", { size: size.toLocaleString(), max: MAX_CSS.toLocaleString() })} error={error ?? (size > MAX_CSS ? t("errors.api.too_long", { value: MAX_CSS }) : undefined)}>
        <textarea
          id="sp-css"
          className="input mono"
          rows={16}
          value={config.css}
          spellCheck={false}
          placeholder={".sub-look .glass {\n  border-width: 2px;\n}"}
          onChange={(e) => set((c) => ({ ...c, css: e.target.value }))}
          aria-invalid={!!error || size > MAX_CSS}
        />
      </Field>
      <p className="text-xs text-[var(--ink-500)]">{t("settings.page.cssNote")}</p>
    </Card>
  );
}
