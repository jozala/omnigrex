import { type ComponentProps, useId } from 'react';
import { labelLook } from './TextField';
import { NativeSelect } from './ui/native-select';

/** A choice of one from a list, with its label above it. */
export function SelectField({
  label,
  ...props
}: Omit<ComponentProps<'select'>, 'id' | 'className'> & { label: string }) {
  const id = useId();
  return (
    <div className={labelLook}>
      <label htmlFor={id}>{label}</label>
      <NativeSelect id={id} className="w-full" {...props} />
    </div>
  );
}
