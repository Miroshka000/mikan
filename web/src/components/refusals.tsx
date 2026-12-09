import { TriangleAlert } from "lucide-react";
import { useEffect, useRef } from "react";
import { t } from "../i18n";

/**
 * What the panel refused with no field of the form to put it under (lib/fields looseErrors),
 * over the form: a refusal of a field the form has not, or of a switch, is never lost.
 */
export function Refusals({ list, className = "mb-4" }: { list: readonly string[]; className?: string }) {
  const box = useRef<HTMLDivElement>(null);
  const said = list.join("\n");
  // Save is at the foot of the drawer: a refusal over a long form comes into view.
  useEffect(() => {
    if (said) box.current?.scrollIntoView({ block: "nearest" });
  }, [said]);
  if (list.length === 0) return null;
  return (
    <div ref={box} className={`banner err items-start ${className}`} role="alert">
      <TriangleAlert size={18} className="shrink-0" aria-hidden />
      <div className="min-w-0">
        <p>{t("errors.refused")}</p>
        <ul className="mt-1 list-disc pl-4">
          {list.map((text, i) => (
            <li key={i}>{text}</li>
          ))}
        </ul>
      </div>
    </div>
  );
}
