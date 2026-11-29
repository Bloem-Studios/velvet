// Deterministic React render accounting for the perf:react ratchet.
//
// React reports every commit to a DevTools global hook when one exists before react-dom loads.
// We install a minimal hook (see setupReactPerf.ts) and, per commit, count component fibers that
// actually rendered. A fiber rendered when it mounted or carries React's PerformedWork flag; a
// subtree whose child pointer is unchanged from the previous tree bailed out and is skipped, the
// same rule React DevTools uses to highlight updates.

interface Fiber {
  tag: number;
  flags: number;
  child: Fiber | null;
  sibling: Fiber | null;
  alternate: Fiber | null;
}

interface FiberRoot {
  current: Fiber;
}

const PERFORMED_WORK = 0b1;
// FunctionComponent, ClassComponent, ForwardRef, MemoComponent, SimpleMemoComponent.
const COMPONENT_TAGS = new Set([0, 1, 11, 14, 15]);

const isComponent = (fiber: Fiber) => COMPONENT_TAGS.has(fiber.tag);

const countMounted = (fiber: Fiber | null): number => {
  let count = 0;
  for (let node = fiber; node; node = node.sibling) {
    if (isComponent(node)) count += 1;
    count += countMounted(node.child);
  }
  return count;
};

const countUpdated = (next: Fiber, prev: Fiber | null): number => {
  if (!prev) return (isComponent(next) ? 1 : 0) + countMounted(next.child);
  let count = isComponent(next) && (next.flags & PERFORMED_WORK) !== 0 ? 1 : 0;
  if (next.child !== prev.child) {
    for (let child = next.child; child; child = child.sibling) {
      count += countUpdated(child, child.alternate);
    }
  }
  return count;
};

/** Component renders in the commit that just finished for `root`. */
export const countRenderedComponents = (root: FiberRoot): number => {
  const current = root.current;
  const previous = current.alternate;
  // The HostRoot itself is not a component; start from its children.
  if (!previous || previous.child === null) return countMounted(current.child);
  if (current.child === previous.child) return 0;
  let count = 0;
  for (let child = current.child; child; child = child.sibling) {
    count += countUpdated(child, child.alternate);
  }
  return count;
};

interface CommitTotals {
  commits: number;
  componentRenders: number;
}

const totals: CommitTotals = { commits: 0, componentRenders: 0 };

export const readCommitTotals = (): CommitTotals => ({ ...totals });

export const resetCommitTotals = (): void => {
  totals.commits = 0;
  totals.componentRenders = 0;
};

type DevtoolsHook = {
  isDisabled: boolean;
  supportsFiber: boolean;
  renderers: Map<number, unknown>;
  inject: (renderer: unknown) => number;
  onCommitFiberRoot: (id: number, root: FiberRoot) => void;
  onCommitFiberUnmount: () => void;
  onPostCommitFiberRoot: () => void;
  onScheduleFiberRoot: () => void;
  checkDCE: () => void;
};

/** Must run before react-dom is imported (vitest setupFiles). */
export const installReactCommitHook = (): void => {
  const target = globalThis as unknown as { __REACT_DEVTOOLS_GLOBAL_HOOK__?: DevtoolsHook };
  if (target.__REACT_DEVTOOLS_GLOBAL_HOOK__) return;
  let nextId = 1;
  const renderers = new Map<number, unknown>();
  target.__REACT_DEVTOOLS_GLOBAL_HOOK__ = {
    isDisabled: false,
    supportsFiber: true,
    renderers,
    inject: (renderer) => {
      const id = nextId++;
      renderers.set(id, renderer);
      return id;
    },
    onCommitFiberRoot: (_id, root) => {
      totals.commits += 1;
      totals.componentRenders += countRenderedComponents(root);
    },
    onCommitFiberUnmount: () => undefined,
    onPostCommitFiberRoot: () => undefined,
    onScheduleFiberRoot: () => undefined,
    checkDCE: () => undefined,
  };
};
