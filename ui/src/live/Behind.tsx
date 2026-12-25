import { useBehind } from './useCurrent';

/** Says quietly that the page does not follow what changes now. What a person wrote is still on it, so nothing hurries. */
export function Behind() {
  return useBehind() ? (
    <p className="meaning">This page does not update by itself now. Load it again to see what changed.</p>
  ) : null;
}
