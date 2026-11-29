import { beforeEach, describe, expect, it, vi } from 'vitest';

import { decidePerformerProposal } from '../performerProposalsApi';
import { decidePerformerProposal as sdkDecidePerformerProposal } from '../../velvet/generated';

vi.mock('../../velvet/generated', () => ({
  countPerformerProposals: vi.fn(),
  decidePerformerProposal: vi.fn(async () => ({ data: undefined })),
  listPerformerProposals: vi.fn(),
}));

describe('decidePerformerProposal', () => {
  beforeEach(() => vi.mocked(sdkDecidePerformerProposal).mockClear());

  it('sends the destination and provider IDs a Move ID card showed', async () => {
    await decidePerformerProposal('library-1', 'rehome', 'move_id', {
      destinationId: 'right',
      providerIds: [{ namespace: 'theporndb', externalId: 'moving' }],
    });
    expect(vi.mocked(sdkDecidePerformerProposal).mock.calls[0]?.[0].body).toEqual({
      decision: 'move_id',
      expectedDestinationId: 'right',
      expectedProviderIds: [{ namespace: 'theporndb', externalId: 'moving' }],
    });
  });

  // A decision without what was shown sends only the decision, as before.
  it('sends only the decision otherwise', async () => {
    await decidePerformerProposal('library-1', 'names', 'merge');
    expect(vi.mocked(sdkDecidePerformerProposal).mock.calls[0]?.[0].body).toEqual({
      decision: 'merge',
    });
  });
});
