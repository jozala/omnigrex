import { useRef } from 'react';
import type { WorkItemTexts } from '../api/client';
import { fieldLook, labelLook, TextField } from '../components/TextField';
import { useNotBlank } from '../notBlank';

type Props = {
  texts: WorkItemTexts;
  readOnly?: boolean;
  onChange: (changed: Partial<WorkItemTexts>) => void;
};

/** The fields for the title and the description of a Work Item. */
export function TextFields({ texts, readOnly, onChange }: Props) {
  const title = useRef<HTMLInputElement>(null);
  useNotBlank(title);
  return (
    <>
      <label className={labelLook}>
        Title
        <input
          ref={title}
          type="text"
          required
          readOnly={readOnly}
          className={fieldLook}
          value={texts.title}
          onChange={(event) => onChange({ title: event.target.value })}
        />
      </label>
      <TextField
        label="Description"
        rows={10}
        readOnly={readOnly}
        value={texts.description}
        onChange={(description) => onChange({ description })}
      />
    </>
  );
}
