import React, { useEffect } from 'react';
import { AppProviders } from './AppProviders';
import { AppRoutes } from './AppRoutes';
import { installJourneyReporting } from '../platform/performance/journeyReporting';
import DiscreetModeGuard from '../modules/discreet/DiscreetModeGuard';
import ProblemReportHost from '../components/problemReports/ProblemReportHost';

// Recent logs and errors for an opt-in problem report, redacted as written, memory only.
// The rings load in their own chunk as the shell starts; until then the reporting
// seam (diagnosticsSink) records nothing, so no bundle that reports carries the rules.
void import('../modules/diagnostics/diagnosticsLog')
  .then((diagnostics) => diagnostics.installDiagnosticsCapture())
  .catch(() => undefined);

function App() {
  useEffect(() => {
    installJourneyReporting();
  }, []);

  return (
    <>
      <AppProviders>
        <AppRoutes />
        {/* The problem report sheet, opened from Settings → Help or a player error. */}
        <ProblemReportHost />
      </AppProviders>
      {/* Outside the providers: it covers the app before any of them has loaded. */}
      <DiscreetModeGuard />
    </>
  );
}

export default App;
