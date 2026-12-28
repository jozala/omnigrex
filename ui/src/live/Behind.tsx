import { useBehind } from './useCurrent';

/** Says quietly that the page does not follow what changes now. To load it again would only lose what a person wrote. */
export function Behind() {
  return useBehind() ? (
    <p className="text-muted-foreground">
      This page does not update by itself now. It catches up once Omnigrex answers again.
    </p>
  ) : null;
}
