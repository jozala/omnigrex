import type { Usage } from '../api/client';
import { amount, count } from './amounts';

// What a usage tells, as the overview, the page of a Work Item, and the page "Usage" show it.

/** The estimated cost. A model without a price is named, because its tokens are not in the amount. */
export function Cost({ usage }: { usage: Usage }) {
  if (usage.cost === undefined) {
    return <span className="no-price">No price</span>;
  }
  const unpriced = usage.models.filter((used) => used.cost === undefined).map((used) => used.model);
  return (
    <>
      {amount(usage.cost)}
      {unpriced.length > 0 && <span className="no-price"> without {unpriced.join(', ')} (no price)</span>}
    </>
  );
}

export function CostMeaning() {
  return <p className="meaning">The cost is an estimate at list prices, and not what is paid with a subscription.</p>;
}

/** The headers of the columns that UsageCells fills. */
export function UsageHeaders() {
  return (
    <>
      <th scope="col" className="figure">
        Estimated cost
      </th>
      <th scope="col" className="figure">
        Input tokens
      </th>
      <th scope="col" className="figure">
        Output tokens
      </th>
      <th scope="col" className="figure">
        Cache reads
      </th>
      <th scope="col" className="figure">
        Cache writes
      </th>
    </>
  );
}

export function UsageCells({ usage }: { usage: Usage }) {
  return (
    <>
      <td data-label="Estimated cost" className="figure">
        <span>
          <Cost usage={usage} />
        </span>
      </td>
      <td data-label="Input tokens" className="figure">
        {count(usage.input_tokens)}
      </td>
      <td data-label="Output tokens" className="figure">
        {count(usage.output_tokens)}
      </td>
      <td data-label="Cache reads" className="figure">
        {count(usage.cache_read_tokens)}
      </td>
      <td data-label="Cache writes" className="figure">
        {count(usage.cache_write_tokens)}
      </td>
    </>
  );
}
