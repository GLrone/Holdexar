/* Update module strings: the update report window (UpdateDialog.vue) and the
   release-notes renderer (UpdateNotes.vue). The persistent notice lives on the
   top status capsule; the settings page no longer hosts a resident update panel. */
export default {
  'updateDialog.title': 'App Update',
  'updateDialog.notesTitle': "What's new in v{version}",
  'updateDialog.notesEmpty': 'This version ships no release notes',
  'updateDialog.releaseDate': 'Released {date}',

  'updateDialog.headChecking': 'Checking for updates',
  'updateDialog.headLatest': 'You are up to date',
  'updateDialog.headUnavailable': 'Update check failed',
  'updateDialog.headAvailable': 'New version v{version} is available',
  'updateDialog.headDownloading': 'Downloading v{version}',
  'updateDialog.headReady': 'v{version} is ready',
  'updateDialog.headFailed': 'Update failed',
  'updateDialog.headUpdated': '🎉 Successfully Updated to v{version}',
  'updateDialog.updatedSub': 'Updated from v{from} to v{to}',
  'updateDialog.updatedBody': 'Current Version: v{version}',
  'updateDialog.updatedBodyWithPrev': 'Successfully updated from v{from} to v{version}',
  'updateDialog.updatedHint': 'The new version is ready. All your data and settings are preserved. Enjoy!',
  'updateDialog.gotIt': 'Got it',

  'updateDialog.checking': 'Checking for updates…',
  'updateDialog.upToDate': 'You are on the latest version (v{version})',
  'updateDialog.checkFailedHint':
    'Could not check for updates — the network may be unreachable. Retry later or download it manually from the releases page.',
  'updateDialog.message':
    'You are on v{current}; v{latest} is available. Updating keeps your library, accounts and settings intact.',
  'updateDialog.whatsNew': "What's new",
  'updateDialog.packageSize': 'Estimated download {size}. You can keep using the app while it downloads.',
  'updateDialog.autoDownload': 'Download and install updates automatically',
  'updateDialog.notifyMe': 'Notify me when a new version is available',
  'updateDialog.receiveBeta': 'Receive Beta test updates',
  'updateDialog.betaBadge': 'Beta',

  'updateDialog.progressLabel': 'Download progress',
  'updateDialog.probe': 'Probing download channels…',
  'updateDialog.verify': 'Verifying download…',
  'updateDialog.extract': 'Extracting package…',
  'updateDialog.eta': 'about {seconds}s left',
  'updateDialog.channel': 'Channel: {channel}',

  'updateDialog.failAssetMissing':
    'No downloadable package exists for this version yet (the release has no asset). Try again later or download it manually.',
  'updateDialog.failNetwork':
    'Every download channel failed. Check your network/proxy and retry, or download manually.',
  'updateDialog.failVerify':
    'Download finished but failed verification and was discarded (a broken package is never installed). Retry or download manually.',
  'updateDialog.failCancelled': 'Download cancelled. The partial download is kept for next time.',
  'updateDialog.failGeneric': 'Update failed. Retry, or download manually from the releases page.',
  'updateDialog.swapFailedBanner': 'The previous update did not finish installing.',
  'updateDialog.swapFailedHint':
    'The swap was likely interrupted by a locked file. Download the update again to retry; if it keeps happening, please send us the update log.',
  'updateDialog.readyBody': 'v{version} is downloaded and verified. Restart the app to install it.',
  'updateDialog.readyHint':
    'The window closes briefly during restart and comes back on the new version; your library and accounts are untouched.',

  'updateDialog.updateNow': 'Update now',
  'updateDialog.downloading': 'Downloading…',
  'updateDialog.retry': 'Retry',
  'updateDialog.cancel': 'Cancel download',
  'updateDialog.toastCancelFailed': 'Could not confirm cancellation. Check the update status and try again.',
  'updateDialog.later': 'Later',
  'updateDialog.restart': 'Restart and update',
  'updateDialog.manualDownload': 'Manual download',
  'updateDialog.skip': 'Skip this version',

  'updateDialog.toastDownloadFailed': 'Could not start the download: {error}',
  'updateDialog.toastRestartUnsupported': 'Browser mode cannot restart the app; please reopen it manually',
  'updateDialog.toastRestartFailed': 'Restart failed; please close and reopen the app manually',
  'updateDialog.toastCloseBlocked': 'Download in progress — cancel it before closing',
  'updateDialog.toastAckFailed': 'Could not save your confirmation. Please try again',
} as const
