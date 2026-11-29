import { createJourneyReporter } from './journeyReporter';
import { sendJourneyTimingsWithSdk } from './journeySdkSender';
import { markDocumentHidden, setJourneySampleSink } from './journeys';

let installed = false;

/** Attaches the batching reporter to the app-wide journey tracker. Idempotent. */
export const installJourneyReporting = (): void => {
  if (installed || typeof window === 'undefined' || typeof document === 'undefined') return;
  installed = true;
  if (document.visibilityState === 'hidden') markDocumentHidden();
  const reporter = createJourneyReporter({
    send: sendJourneyTimingsWithSdk,
    target: window,
    document,
    onHidden: markDocumentHidden,
  });
  setJourneySampleSink(reporter.record);
};
