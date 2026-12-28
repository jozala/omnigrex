import type { Usage } from '../api/client';
import { amount } from './amounts';

/** The names of the models without a price, each once. Their tokens are in no cost. */
export const unpricedOf = (usages: Usage[]): string =>
  [
    ...new Set(
      usages.flatMap(({ models }) => models.filter(({ cost }) => cost === undefined)).map(({ model }) => model),
    ),
  ].join(', ');

/** The estimated cost, with the models that it leaves out. */
export function Cost({ usage }: { usage: Usage }) {
  if (usage.cost === undefined) {
    return <span className="font-normal text-muted-foreground">No price</span>;
  }
  const unpriced = unpricedOf([usage]);
  return (
    <>
      <span className="whitespace-nowrap">{amount(usage.cost)}</span>
      {unpriced && (
        <span className="block font-normal text-muted-foreground">
          {' '}
          without {unpriced} <span className="whitespace-nowrap">(no price)</span>
        </span>
      )}
    </>
  );
}

export function CostMeaning() {
  return (
    <p className="text-muted-foreground">
      The cost is an estimate at list prices, and not what is paid with a subscription.
    </p>
  );
}
