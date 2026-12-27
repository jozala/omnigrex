const dollars = new Intl.NumberFormat('en-US', { style: 'currency', currency: 'USD' });
const counts = new Intl.NumberFormat('en-US');

/** A cost of the API, rounded to cents from its exact digits. What cost less than a cent does not look free. */
export function amount(cost: string): string {
  return /^0\.00\d*[1-9]/.test(cost) ? `< ${dollars.format(0.01)}` : dollars.format(cost as `${number}`);
}

export function count(tokens: number): string {
  return counts.format(tokens);
}
