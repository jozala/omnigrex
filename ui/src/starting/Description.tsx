import { useState } from 'react';
import { api, type TextEdit, type WorkItemPage, type WorkItemTexts } from '../api/client';
import { Decided } from '../Decided';
import { Markdown } from '../Markdown';
import { notBlank } from '../notBlank';
import { useWrites } from '../writes';
import './starting.css';

/**
 * What a person writes, and the texts that they started from or saved last. A text is missing there after a save of it
 * without an answer, since nobody knows whether Omnigrex took it.
 */
type Draft = { from: Partial<WorkItemTexts>; texts: WorkItemTexts };

/** What the person changed, or may have changed without an answer. The rest is left out, so that saving takes back nothing that somebody else changed meanwhile. */
function editOf({ from, texts }: Draft): TextEdit | undefined {
  if (texts.description === from.description) {
    return texts.title === from.title ? undefined : { title: texts.title };
  }
  return texts.title === from.title ? { description: texts.description } : texts;
}

/** The description of the Work Item, and the form that edits it with the title (UI-Q5). */
export function Description({ page, readAgain }: { page: WorkItemPage; readAgain: () => void }) {
  const { sending, decision, submit } = useWrites();
  const [draft, setDraft] = useState<Draft>();
  const { reference, title } = page.work_item;
  const current = { title, description: page.description ?? '' };

  const change = (changed: Partial<WorkItemTexts>) =>
    setDraft((now) => now && { ...now, texts: { ...now.texts, ...changed } });

  async function save(saved: Draft) {
    if (sending) {
      return;
    }
    const body = editOf(saved);
    if (body === undefined) {
      setDraft(undefined);
      return;
    }
    const decided = await submit(body, (key) =>
      api.POST('/api/work-items/{reference}/texts', {
        params: { path: { reference }, header: { 'Idempotency-Key': key } },
        body,
      }),
    );
    if (decided?.status === 'accepted') {
      // What the person changed while the texts were on their way is still to be saved.
      setDraft((now) => (now === saved ? undefined : now && { ...now, from: saved.texts }));
      readAgain();
    } else if (decided?.status === 'failed') {
      const from = { ...saved.from };
      for (const sent of Object.keys(body) as (keyof WorkItemTexts)[]) {
        delete from[sent];
      }
      setDraft((now) => now && { ...now, from });
    }
  }

  function cancel() {
    setDraft(undefined);
    if (decision?.status === 'failed') {
      // Omnigrex may have taken the texts all the same.
      readAgain();
    }
  }

  return (
    <section aria-labelledby="description">
      <h2 id="description">Description</h2>
      {draft ? (
        <form
          className="writing"
          onSubmit={(event) => {
            event.preventDefault();
            save(draft);
          }}
        >
          <label>
            Title
            <input
              type="text"
              required
              value={draft.texts.title}
              onChange={(event) => {
                notBlank(event);
                change({ title: event.target.value });
              }}
            />
          </label>
          <label>
            Description
            <textarea
              rows={10}
              value={draft.texts.description}
              onChange={(event) => change({ description: event.target.value })}
            />
          </label>
          <div className="buttons">
            <button type="submit">Save</button>
            <button type="button" disabled={sending} onClick={cancel}>
              Cancel
            </button>
          </div>
        </form>
      ) : (
        <>
          {page.description ? (
            <Markdown text={page.description} />
          ) : (
            <p className="meaning">There is no description.</p>
          )}
          <button type="button" onClick={() => setDraft({ from: current, texts: current })}>
            Edit
          </button>
        </>
      )}
      <Decided sending={sending} decision={decision} />
    </section>
  );
}
