import { ChartColumn, House, Inbox, type LucideIcon, Menu as MenuIcon, Plus } from 'lucide-react';
import { type ReactNode, type RefObject, useEffect, useRef, useState } from 'react';
import { api } from '../api/client';
import { useLoaded } from '../useLoaded';
import { cn } from './cn';
import { Button, buttonVariants } from './ui/button';
import { Sheet, SheetContent, SheetTitle, SheetTrigger } from './ui/sheet';

const newWorkItem = '/work-items/new';

type Props = {
  /** The path of the page, which the navigation marks. */
  path: string;
  /** How many Work Items wait for a person. */
  waiting: number;
  children: ReactNode;
};

/** What every page has around its contents: the navigation at the side, or on a phone a bar with a menu and the way to a new Work Item. */
export function AppShell({ children, ...props }: Props) {
  // When that fails, the page itself tells why.
  const me = useLoaded('me', (signal) => api.GET('/api/me', { signal }));
  const home = useRef<HTMLAnchorElement>(null);
  const navigation = <Navigation {...props} person={me.status === 'loaded' ? me.data.name : undefined} />;
  return (
    <div className="md:flex md:items-start">
      <header className="flex h-14 shrink-0 items-center gap-1 border-b border-border bg-sidebar pr-2 pl-4 md:sticky md:top-0 md:h-dvh md:w-56 md:flex-col md:items-stretch md:gap-4 md:overflow-y-auto md:border-r md:border-b-0 md:px-3 md:py-5">
        <a ref={home} href="/" className="flex min-h-11 items-center gap-2 font-bold md:px-2 md:pointer-fine:min-h-9">
          <img src="/favicon.png" alt="" className="size-6" />
          Omnigrex
        </a>
        <a
          href={newWorkItem}
          aria-label="New Work Item"
          aria-current={props.path === newWorkItem ? 'page' : undefined}
          className={buttonVariants({
            variant: 'ghost',
            size: 'icon',
            className: 'ms-auto aria-[current]:bg-accent md:hidden',
          })}
        >
          <Plus />
        </a>
        <Menu instead={home}>{navigation}</Menu>
        <div className="hidden grow md:flex">{navigation}</div>
      </header>
      <main className="min-w-0 grow">{children}</main>
    </div>
  );
}

/** Where the classes that begin with `md:` apply. */
const wide = '(width >= 48rem)';

type MenuProps = {
  /** What gets the focus when the button is gone. */
  instead: RefObject<HTMLElement | null>;
  children: ReactNode;
};

/** The navigation on a phone, which a button opens. */
function Menu({ instead, children }: MenuProps) {
  const [open, setOpen] = useState(false);
  // Turned to its side, a phone can be wide enough for the navigation beside the page.
  useEffect(() => {
    const screen = matchMedia(wide);
    const close = () => setOpen(false);
    screen.addEventListener('change', close);
    return () => screen.removeEventListener('change', close);
  }, []);
  return (
    <Sheet open={open} onOpenChange={setOpen}>
      <SheetTrigger aria-label="Menu" render={<Button variant="ghost" size="icon" className="md:hidden" />}>
        <MenuIcon />
      </SheetTrigger>
      <SheetContent className="bg-sidebar" finalFocus={() => (matchMedia(wide).matches ? instead.current : true)}>
        <SheetTitle className="flex h-14 shrink-0 items-center px-5">Menu</SheetTitle>
        <div className="flex grow px-3 pb-5">{children}</div>
      </SheetContent>
    </Sheet>
  );
}

function Navigation({ path, waiting, person }: Omit<Props, 'children'> & { person?: string }) {
  return (
    <div className="flex min-w-0 grow flex-col gap-4">
      <nav aria-label="Omnigrex" className="flex flex-col gap-0.5">
        <Place to={newWorkItem} icon={Plus} path={path} className={buttonVariants({ className: 'mb-3' })}>
          New Work Item
        </Place>
        <Place to="/" icon={House} path={path}>
          Home
          {waiting > 0 && (
            <>
              {' '}
              <span className="ms-auto text-xs font-medium text-muted-foreground">{waiting} waiting</span>
            </>
          )}
        </Place>
        <Place to="/inbox" icon={Inbox} path={path}>
          Inbox
        </Place>
        <Place to="/usage" icon={ChartColumn} path={path}>
          Usage
        </Place>
      </nav>
      {person && (
        <p className="mt-auto flex items-center gap-2.5 px-2 text-sm">
          <span
            aria-hidden="true"
            className="flex size-8 shrink-0 items-center justify-center rounded-full bg-primary font-bold text-primary-foreground"
          >
            {[...person][0]?.toUpperCase()}
          </span>
          <span className="min-w-0 wrap-anywhere">
            <span className="sr-only">Signed in as </span>
            <span>{person}</span>
          </span>
        </p>
      )}
    </div>
  );
}

type PlaceProps = { to: string; icon: LucideIcon; path: string; className?: string; children: ReactNode };

function Place({ to, icon: Icon, path, className, children }: PlaceProps) {
  return (
    <a
      href={to}
      aria-current={path === to ? 'page' : undefined}
      className={cn(
        'flex min-h-11 items-center gap-2.5 rounded-md px-2.5 text-sm hover:bg-accent aria-[current]:bg-accent aria-[current]:font-semibold md:pointer-fine:min-h-9',
        className,
      )}
    >
      <Icon className="size-4 shrink-0" />
      {children}
    </a>
  );
}
