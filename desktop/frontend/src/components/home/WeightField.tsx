import { NumberField } from "@heroui/react";
import { Minus, Plus } from "lucide-react";
import { useI18n } from "../../i18n/i18n";

export default function WeightField({ label, weight, disabled, onWeightChange }: {
  label: string;
  weight: number;
  disabled: boolean;
  onWeightChange: (value: number) => void;
}) {
  const { locale } = useI18n();
  return (
    <NumberField aria-label={label} value={weight} minValue={1} maxValue={100} step={1}
      isDisabled={disabled} isWheelDisabled
      incrementAriaLabel={(locale === "en" ? "Increase " : "提高 ") + label}
      decrementAriaLabel={(locale === "en" ? "Decrease " : "降低 ") + label}
      onChange={value => {
        // A temporarily empty field should restore the saved weight on blur.
        if (Number.isInteger(value) && value !== weight) onWeightChange(value);
      }}>
      <NumberField.Group>
        <NumberField.DecrementButton><Minus size={14} /></NumberField.DecrementButton>
        <NumberField.Input />
        <NumberField.IncrementButton><Plus size={14} /></NumberField.IncrementButton>
      </NumberField.Group>
    </NumberField>
  );
}
