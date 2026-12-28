import { Button as ButtonPrimitive } from '@base-ui/react/button';
import { cn } from '../cn';

const base =
  'inline-flex max-w-full shrink-0 cursor-pointer items-center justify-center gap-2 rounded-md text-sm font-medium transition-colors wrap-anywhere data-disabled:cursor-not-allowed data-disabled:bg-accent data-disabled:text-muted-foreground [&_svg]:size-4 [&_svg]:shrink-0';

const variants = {
  /** What a person usually does next, of which a place has one at most. */
  primary: 'border-0 bg-primary text-primary-foreground hover:bg-primary/90',
  /** Leads somewhere, or does something of less weight. */
  outline: 'border border-input bg-card text-foreground hover:bg-accent',
  /** An icon that needs no frame of its own. */
  ghost: 'border-0 bg-transparent text-foreground hover:bg-accent',
};

// A finger hits what is 44 pixels high, also on a phone held sideways, which is as wide as `md`.
const sizes = {
  default: 'min-h-11 px-3.5 md:pointer-fine:min-h-9',
  icon: 'size-11 [&_svg]:size-5 md:pointer-fine:size-9 md:pointer-fine:[&_svg]:size-4',
};

type Look = { variant?: keyof typeof variants; size?: keyof typeof sizes; className?: string };

/** The look of a button, for a link that has it, too. */
export const buttonVariants = ({ variant = 'outline', size = 'default', className }: Look) =>
  cn(base, variants[variant], sizes[size], className);

export function Button({ variant, size, className, ...props }: ButtonPrimitive.Props & Look) {
  return <ButtonPrimitive className={buttonVariants({ variant, size, className })} {...props} />;
}
