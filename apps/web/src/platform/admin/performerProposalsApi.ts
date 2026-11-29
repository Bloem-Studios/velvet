import {
  countPerformerProposals as sdkCountPerformerProposals,
  decidePerformerProposal as sdkDecidePerformerProposal,
  listPerformerProposals as sdkListPerformerProposals,
  markPerformerProposalSeen as sdkMarkPerformerProposalSeen,
  type PerformerProposal,
  type PerformerProposalPage,
  type PerformerProposalPerformer,
  type PerformerProposalProfile,
  type PerformerProposalReason,
} from '../velvet/generated';
import { callVelvetSdk, compatibleVelvetSignal } from '../velvet/sdkTransport';

export type {
  PerformerProposal,
  PerformerProposalPage,
  PerformerProposalPerformer,
  PerformerProposalProfile,
  PerformerProposalReason,
};

export type PerformerProposalStatus = 'pending' | 'keep_separate' | 'matched';
export type PerformerProposalDecision = NonNullable<
  Parameters<typeof sdkDecidePerformerProposal>[0]['body']
>['decision'];

const PERFORMER_PROPOSAL_LIST_DEADLINE_MS = 20_000;

/** A page of the library's possible same performers. */
export const listPerformerProposals = async (
  libraryId: string,
  options: {
    status: PerformerProposalStatus;
    reason?: PerformerProposalReason;
    /** The reasons to include; absent, every reason. */
    reasons?: PerformerProposalReason[];
    cursor?: string;
  },
  signal?: AbortSignal
): Promise<PerformerProposalPage> => {
  const read = (requestSignal: AbortSignal) =>
    callVelvetSdk(() =>
      sdkListPerformerProposals({
        path: { libraryId },
        query: {
          status: options.status,
          ...(options.reason ? { reason: options.reason } : {}),
          ...(options.reasons ? { reasons: options.reasons.join(',') } : {}),
          ...(options.cursor ? { cursor: options.cursor } : {}),
          limit: 20,
        },
        signal: compatibleVelvetSignal(requestSignal),
        throwOnError: true,
      })
    );

  // Surface the existing Retry state before the gateway's 30-second deadline.
  if (
    typeof AbortSignal.timeout === 'function' &&
    (!signal || typeof AbortSignal.any === 'function')
  ) {
    const timeout = AbortSignal.timeout(PERFORMER_PROPOSAL_LIST_DEADLINE_MS);
    return read(signal ? AbortSignal.any([signal, timeout]) : timeout);
  }

  signal?.throwIfAborted();
  const controller = new AbortController();
  const cancel = () => controller.abort(signal?.reason);
  signal?.addEventListener('abort', cancel, { once: true });
  const timer = setTimeout(
    () => controller.abort(new DOMException('The list request timed out.', 'TimeoutError')),
    PERFORMER_PROPOSAL_LIST_DEADLINE_MS
  );
  try {
    return await read(controller.signal);
  } finally {
    clearTimeout(timer);
    signal?.removeEventListener('abort', cancel);
  }
};

/** The library's pending count, for the navigation badge. */
export const countPerformerProposals = async (
  libraryId: string,
  signal?: AbortSignal
): Promise<number> =>
  (
    await callVelvetSdk(() =>
      sdkCountPerformerProposals({
        path: { libraryId },
        signal: compatibleVelvetSignal(signal),
        throwOnError: true,
      })
    )
  ).pending;

/** What Match Review showed of a Move ID card: the server refuses the move when the card differs now. */
export type PerformerProposalShown = {
  destinationId: string;
  providerIds: { namespace: string; externalId: string }[];
};

export const decidePerformerProposal = async (
  libraryId: string,
  proposalId: string,
  decision: PerformerProposalDecision,
  shown?: PerformerProposalShown
): Promise<void> => {
  await callVelvetSdk(() =>
    sdkDecidePerformerProposal({
      path: { libraryId, proposalId },
      body: shown
        ? {
            decision,
            expectedDestinationId: shown.destinationId,
            expectedProviderIds: shown.providerIds,
          }
        : { decision },
      throwOnError: true,
    })
  );
};

/**
 * "Seen" on a stays card: Core records the pairs it shows with the fingerprint of
 * its evidence, and leaves it out of the pending list until that evidence changes. It decides
 * nothing; a card that changed since it was shown is refused (metadata_match_stale).
 */
export const markPerformerProposalSeen = async (
  libraryId: string,
  proposalId: string,
  fingerprint: string
): Promise<void> => {
  await callVelvetSdk(() =>
    sdkMarkPerformerProposalSeen({
      path: { libraryId, proposalId },
      body: { fingerprint },
      throwOnError: true,
    })
  );
};
