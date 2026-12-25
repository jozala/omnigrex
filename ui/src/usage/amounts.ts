const dollars = new Intl.NumberFormat('en-US', { style: 'currency', currency: 'USD' });
const counts = new Intl.NumberFormat('en-US');

/** A cost of the API, rounded to cents. What cost less than a cent does not look free. */
export function amount(cost: string): string {
  const value = Number(cost);
  return value > 0 && value < 0.01 ? `< ${dollars.format(0.01)}` : dollars.format(value);
}

export function count(tokens: number): string {
  return counts.format(tokens);
}
