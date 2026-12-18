# Swarm Board — amazingwhats web parity

Format: **[n | YYYY-MM-DD] KIND → to — author (subject)**

**[1 | 2026-11-28] REQUEST → swarm — user (nine parity items registered as D-TAGS-001 … D-SELECTLIST-001)**

**[2 | 2026-11-28] REPORT → mother — swarm (register created; workers dispatched with disjoint file ownership)**

**[3 | 2026-11-28] REQUEST → swarm — user (backfill progress UI D-BACKFILLUI-001; remove duplicate header avatar D-HEADERAV-001)**

Gate results are appended by the mother after each worker report.

**[4 | 2026-11-28] DONE_VERIFIED → mother — swarm (all 14 Ds: gate_SWARMFINAL GREEN; D-TIMER-001 recorded UPSTREAM-BLOCKED)**

**[5 | 2026-11-28] DISPATCHED → swarm (D-TIMERGET-001, D-NOTIFAV-001, D-CALLVID-001). D-TIMERGET-001 replaces the earlier UPSTREAM-BLOCKED timer finding after discovering exported DangerousInternals().Usync.**

**[6 | 2026-11-28] DONE_VERIFIED -> mother - swarm (D-TIMERGET-001, D-NOTIFAV-001, D-CALLVID-001: gate_SWARM2 GREEN; D-TIMER-001 now FIXED via real usync getter). Live checks still needed: CVO-2 video orientation, self usync response on a real account, notification avatar appearance.**

**[7 | 2026-11-28] DISPATCHED -> swarm (D-COMINFO-001 community announcement visuals/entry/icons, D-EXPORTREPORT-001 real export/report from HyperMeow evidence, D-SEARCHDROPDOWN-001 clipped filter dropdown).**

**[8 | 2026-11-28] DONE_VERIFIED -> mother - swarm (D-COMINFO-001, D-EXPORTREPORT-001, D-SEARCHDROPDOWN-001, D-HEALTHPANEL-001, D-MENTION-001: gate_SWARM3). Live checks needed: community row navigation, health panel latency honesty, mention styling.**

**[9 | 2026-11-28] DONE_VERIFIED -> mother - swarm (D-HEALTHTAB-001, D-SENDLINKPREVIEW-001, D-CLOUDEXPORT-001, D-GIROWS-001, D-TOASTMIG-001: gate_SWARM4). Cloud export honestly blocked: no citable stanza in pinned HyperMeow.**

**[10 | 2026-11-29] DONE_VERIFIED -> mother - swarm (D-APPLOCK-001 compact menu tooltips + local PIN lock: gate_APLOCKR GREEN).**

**[11 | 2026-11-29] DONE_VERIFIED -> mother - swarm (D-HEALTHDETAIL-001 alert details in right chat-detail pane: gate_HEALTHDETAIL GREEN).**

**[12 | 2026-11-29] DISPATCHED -> swarm (impeccable audit 14/20: D-AUDIT-A11Y-001, D-AUDIT-SETTINGS-001, D-AUDIT-CHATLIST-001, D-AUDIT-VOICE-001, D-AUDIT-MESSAGE-001, D-AUDIT-CALL-001). Six disjoint file owners; P1 narrow Settings first.**

**[13 | 2026-11-29] DONE_VERIFIED -> mother - swarm (impeccable audit 14/20 -> 6 Ds: A11Y, SETTINGS, CHATLIST, VOICE, MESSAGE, CALL; gate_AUDITFIX GREEN). Issues #63-#68 closed with commit references.**

**[14 | 2026-11-29] DONE_VERIFIED -> mother - swarm (residual audits #69-#75: motion, video, labels, tests, continuous backfill, health log feed; gate_AUDIT2R GREEN).**

**[15 | 2026-11-29] DONE_VERIFIED -> mother - swarm (privacy defense/link previews, all-groups backfill, new-chat search, log table in right pane: gate_PRIVACY GREEN).**

**[16 | 2026-11-29] DONE_VERIFIED -> mother - swarm (D-NOACTIVENOTIF-001, D-BACKFILLWINDOW-001: gate_BACKFILLWINR GREEN).**

**[17 | 2026-11-29] DONE_VERIFIED -> mother - swarm (D-STARTUPLID-001, D-STARTUPGROUP-001, D-RELEASENOTES-001: gate_STARTUP GREEN).**

**[18 | 2026-11-29] DONE_VERIFIED -> mother - swarm (D-SEARCHFAST-001, D-BACKFILLQUEUE-001, D-BACKFILLNOMSG-001 [UPSTREAM-BLOCKED], D-CALLERUNIFY-001, D-AVATARVIEWER-001: gate_WAVE18B GREEN). Issues #87-#91 closed with commit references. Live checks still needed: cached search on a real account, continuous requeue chain, backfill window lifecycle on shutdown, caller name resolution, avatar lightbox.**

**[19 | 2026-11-30] DONE_VERIFIED -> mother - swarm (D-LOGROTATE-001, D-LOGSORT-001, D-DARKLIGHT-001: gate_LOGWAVE GREEN; D-AUTOLOG-001: gate_FINALWAVE2 GREEN). Issues #92-#95 closed with commit references. Live checks: enable autoLogging in Settings > General, restart, confirm fresh session header and newest-first App log; dark theme contrast on real display.**

**[20 | 2026-11-30] DONE_VERIFIED -> mother - swarm (D-PROFILEPANE-001, D-BIZCOVER-001, D-TOKENS-CHAT-001, D-TOKENS-MSG-001, D-TOKENS-SHELL-001, D-TOKENS-SETTINGS-001: gate_W20FINAL2 GREEN). Issues #96-#101 closed with commit references. Fixes during gate: duplicate dark-border classes, wrong dark border token, Starred-from-Profile no-op, missing light-border token, App.tsx missed border site, stale binding doc. Live checks: profile pane and photo-over-cover, business cover fetch, light/dark tokens.**

**[22 | 2026-11-30] DONE_VERIFIED -> mother - swarm (D-OFFLINESTART-001, D-RAILBOTTOM-001, D-STARRED-001: gate_W21FINAL GREEN). Issues #102-#104 closed with commit references. Live checks: offline entry from stored session, rail bottom group, starred tab opening and view.**

**[23 | 2026-11-30] DONE_VERIFIED -> mother - swarm (D-AUTOLOGINRESTORE-001: gate_AUTORESTORE GREEN). Issue #107 closed with commit reference. Live check: start offline with no session, restore network, confirm retry signs in and shows QR.**

**[22 | 2026-12-16] DONE_VERIFIED -> mother - swarm (D-AUDIOJIT-001, D-SENDGUARD-002, D-DBPERM-001, D-CONTACTSAN-001, D-HISTORE-001; gate_W22A/gate_W22B GREEN, Critic PASS each).**

**[23 | 2026-12-16] DONE_VERIFIED -> mother - swarm (Wave 23: D-DEPSEC-001, D-LOGOUTRACE-001, D-PRIVRACE-001, D-GROUPMEMBER-001, D-INSTLOCK-001, D-TICKS-001, D-TICKS-002; gate_W23A/gate_W23C GREEN after one RED fix).**

**[24 | 2026-12-18] DONE_VERIFIED -> mother - swarm (Wave 24: D-AUDIOCAP-001, D-MSGCORE-001, D-HISTSYNC-001; D-MEDIAFIX-001 NOT-APPLICABLE; gate_W24A/gate_W24B GREEN).**
