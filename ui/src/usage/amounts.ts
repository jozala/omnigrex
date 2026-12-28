const dollars = new Intl.NumberFormat('en-US', { style: 'currency', currency: 'USD' });
const counts = new Intl.NumberFormat('en-US');

/** A cost of the API, rounded to cents from its exact digits. What cost less than a cent does not look free. */
export function amount(cost: string): string {
  return /^0\.00\d*[1-9]/.test(cost) ? `< ${dollars.format(0.01)}` : dollars.format(cost as `${number}`);
}

/** The exact sum of costs of the API. One of floating-point numbers can be a cent off once it is rounded. */
export function sum(costs: string[]): string {
  const decimals = Math.max(1, ...costs.map((cost) => cost.split('.')[1]?.length ?? 0));
  const total = costs.reduce((total, cost) => {
    const [whole, part = ''] = cost.split('.');
    return total + BigInt(whole + part.padEnd(decimals, '0'));
  }, 0n);
  const digits = `${total}`.padStart(decimals + 1, '0');
  return `${digits.slice(0, -decimals)}.${digits.slice(-decimals)}`;
}

export function count(tokens: number): string {
  return counts.format(tokens);
}
