import type { Color } from "@/api/types";
import { ColorDot } from "@/components/label-badge";
import { t } from "@/i18n";
import { colors } from "@/lib/colors";
import { SelectField } from "./form";

export function ColorField({
  value,
  onChange,
}: {
  value: string;
  onChange: (color: Color) => void;
}) {
  return (
    <SelectField
      label={t("settings.color")}
      value={value}
      onChange={(next) => onChange(next as Color)}
      options={colors.map((color) => ({
        value: color,
        label: (
          <>
            <ColorDot color={color} />
            {t(`common.color.${color}`)}
          </>
        ),
      }))}
    />
  );
}
