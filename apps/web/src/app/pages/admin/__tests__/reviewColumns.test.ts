import { describe, expect, it } from 'vitest';
import type { PerformerProposal } from '../../../../platform/admin/performerProposalsApi';
import { reviewColumns } from '../performerReview/reviewColumns';

// A record holding two StashDB people: a person column whose provider gave no
// name never takes the record's name, which is often the other person's.
const split = (scenes: PerformerProposal['scenes']): PerformerProposal =>
  ({
    id: 'split',
    kind: 'split',
    reason: 'stashdb_people_differ',
    status: 'pending',
    nameKeys: [],
    corroborations: [],
    contradictions: [],
    stashdbPeople: [],
    mergeable: false,
    observedAt: '2026-11-19T00:00:00Z',
    performers: [
      {
        id: 'record',
        name: 'Aida Rains',
        missing: false,
        aliases: [],
        sceneCount: 4,
        providerIds: [
          { namespace: 'stashdb', externalId: 'a02ac289-full' },
          { namespace: 'stash-box:stashdb.org:performer', externalId: '4b698998-stub' },
        ],
        providerProfiles: [
          {
            namespace: 'stashdb',
            externalId: 'a02ac289-full',
            profile: { name: 'Aida Rains', links: [], studios: [] },
          },
          {
            namespace: 'stash-box:stashdb.org:performer',
            externalId: '4b698998-stub',
            profile: { links: [], studios: [] },
          },
        ],
      },
    ],
    scenes,
  }) as PerformerProposal;

const names = (proposal: PerformerProposal) =>
  reviewColumns(proposal).map((column) => [column.providerId?.externalId, column.name]);

describe('reviewColumns', () => {
  it('names a person with no name of its own by its scene credit', () => {
    expect(
      names(
        split([
          {
            id: 'scene',
            title: 'Scene',
            credits: [
              {
                provider: 'theporndb',
                namespace: 'theporndb',
                externalId: '4b698998-stub',
                name: 'Not her',
              },
              { provider: 'stashdb', namespace: 'stashdb', externalId: '4b698998-stub', name: ' ' },
              {
                provider: 'stashdb',
                namespace: 'stashdb',
                externalId: '4b698998-stub',
                name: 'Aida Paradise',
              },
            ],
          },
        ])
      )
    ).toEqual([
      ['a02ac289-full', 'Aida Rains'],
      ['4b698998-stub', 'Aida Paradise'],
    ]);
  });

  it('names a person with no name and no credit by its short ID, never the record’s name', () => {
    expect(names(split([]))).toEqual([
      ['a02ac289-full', 'Aida Rains'],
      ['4b698998-stub', '4b698998'],
    ]);
  });
});
