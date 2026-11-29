import { describe, expect, it } from 'vitest';

import {
  compareRenderCounts,
  formatRenderComparison,
  nextRenderBaseline,
} from '../reactCommitBaseline';
import { countRenderedComponents } from '../reactCommitCounter';

describe('react commit baseline ratchet', () => {
  const baseline = {
    browse: { commits: 5, componentRenders: 100 },
    detail: { commits: 3, componentRenders: 40 },
  };

  it('gates component renders and reports commits without gating them', () => {
    const rows = compareRenderCounts(
      {
        browse: { commits: 6, componentRenders: 101 },
        detail: { commits: 2, componentRenders: 40 },
        home: { commits: 1, componentRenders: 9 },
      },
      baseline
    );
    expect(rows.map((row) => `${row.scenario}.${row.metric}:${row.status}`)).toEqual([
      'browse.commits:info',
      'browse.componentRenders:regressed',
      'detail.commits:info',
      'detail.componentRenders:ok',
      'home.commits:info',
      'home.componentRenders:new',
    ]);
    expect(formatRenderComparison(rows)).toContain('regressed');
  });

  it('updates only downward unless regressions are allowed', () => {
    const current = {
      browse: { commits: 7, componentRenders: 90 },
      home: { commits: 1, componentRenders: 9 },
    };
    expect(nextRenderBaseline(current, baseline)).toEqual({
      browse: { commits: 5, componentRenders: 90 },
      detail: { commits: 3, componentRenders: 40 },
      home: { commits: 1, componentRenders: 9 },
    });
    expect(nextRenderBaseline(current, baseline, { allowRegression: true }).browse).toEqual({
      commits: 7,
      componentRenders: 90,
    });
  });
});

describe('countRenderedComponents', () => {
  type TestFiber = {
    tag: number;
    flags: number;
    child: TestFiber | null;
    sibling: TestFiber | null;
    alternate: TestFiber | null;
  };
  const fiber = (tag: number, flags = 0, child: TestFiber | null = null): TestFiber => ({
    tag,
    flags,
    child,
    sibling: null,
    alternate: null,
  });

  it('counts every component on mount and skips host nodes', () => {
    const leaf = fiber(0);
    const host = fiber(5, 0, leaf);
    const app = fiber(0, 1, host);
    const root = fiber(3, 0, app);
    expect(countRenderedComponents({ current: root })).toBe(2);
  });

  it('counts only components with performed work and skips bailed-out subtrees', () => {
    const oldLeaf = fiber(0, 1);
    const prevApp = fiber(0, 1, oldLeaf);
    const prevRoot = fiber(3, 0, prevApp);
    // App re-rendered; its child subtree bailed out (same child pointer).
    const nextApp = fiber(0, 1, oldLeaf);
    nextApp.alternate = prevApp;
    const nextRoot = fiber(3, 0, nextApp);
    nextRoot.alternate = prevRoot;
    expect(countRenderedComponents({ current: nextRoot })).toBe(1);
  });
});
