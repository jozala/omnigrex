import { useState } from 'react';
import { api, type WorkItemPage, type WorkItemTexts } from '../api/client';
import { Decided } from '../Decided';
import { Markdown } from '../Markdown';
import { notBlank } from '../notBlank';
import { useWrites } from '../writes';
import './starting.css';

/** The description of the Work Item, and the form that edits it with the title (UI-Q5). */
export function Description({ page, readAgain }: { page: WorkItemPage; readAgain: () => void }) {
  const { sending, decision, submit } = useWrites();
  const [texts, setTexts] = useState<WorkItemTexts>();
  const { reference, title } = page.work_item;

  async function save(body: WorkItemTexts) {
    const decided = await submit(body, (key) =>
      api.POST('/api/work-items/{reference}/texts', {
        params: { path: { reference }, header: { 'Idempotency-Key': key } },
        body,
      }),
    );
    if (decided?.status === 'accepted') {
      // What the person changed while the texts were on their way is still to be saved.
      setTexts((now) => (now === body ? undefined : now));
      readAgain();
    }
  }

  return (
    <section aria-labelledby="description">
      <h2 id="description">Description</h2>
      {texts ? (
        <form
          className="starting"
          onSubmit={(event) => {
            event.preventDefault();
            save(texts);
          }}
        >
          <label>
            Title
            <input
              type="text"
              required
              value={texts.title}
              onChange={(event) => {
                notBlank(event);
                setTexts({ ...texts, title: event.target.value });
              }}
            />
          </label>
          <label>
            Description
            <textarea
              rows={10}
              value={texts.description}
              onChange={(event) => setTexts({ ...texts, description: event.target.value })}
            />
          </label>
          <div className="buttons">
            <button type="submit" disabled={sending}>
              Save
            </button>
            <button type="button" disabled={sending} onClick={() => setTexts(undefined)}>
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
          <button type="button" onClick={() => setTexts({ title, description: page.description ?? '' })}>
            Edit
          </button>
        </>
      )}
      <Decided sending={sending} decision={decision} />
    </section>
  );
}
