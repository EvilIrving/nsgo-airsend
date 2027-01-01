package dev.oneo.nsgo;

import android.accessibilityservice.AccessibilityService;
import android.content.ClipData;
import android.content.ClipboardManager;
import android.content.Context;
import android.os.Bundle;
import android.os.Handler;
import android.os.Looper;
import android.view.accessibility.AccessibilityEvent;
import android.view.accessibility.AccessibilityNodeInfo;
import java.util.ArrayList;
import java.util.List;
import java.util.Locale;
import java.util.Map;

/** Fills the title and body fields of the target app's editor and stops before publishing. */
public final class AirSendA11yService extends AccessibilityService {
    private static volatile boolean connected;
    private final Handler handler = new Handler(Looper.getMainLooper());
    private String activeDraftId = "";
    private int attempts;
    private boolean scheduled;

    static boolean isConnected() {
        return connected;
    }

    @Override
    protected void onServiceConnected() {
        super.onServiceConnected();
        connected = true;
    }

    @Override
    public void onDestroy() {
        connected = false;
        super.onDestroy();
    }

    @Override
    public void onInterrupt() {
        // onInterrupt() is a transient feedback pause; the AccessibilityService remains connected!
    }

    @Override
    public void onAccessibilityEvent(AccessibilityEvent event) {
        FillJob job = FillJobStore.get();
        if (job == null || event == null) return;
        if (!job.draftId.equals(activeDraftId)) {
            activeDraftId = job.draftId;
            attempts = 0;
        }
        CharSequence pkg = event.getPackageName();
        if (pkg == null || !job.pkg.equals(pkg.toString())) return;
        if (scheduled) return;
        scheduled = true;
        handler.postDelayed(this::attempt, 350);
    }

    private void attempt() {
        scheduled = false;
        FillJob job = FillJobStore.get();
        if (job == null) return;
        if (!job.draftId.equals(activeDraftId)) {
            activeDraftId = job.draftId;
            attempts = 0;
        }
        if (System.currentTimeMillis() > job.deadline) {
            report(job, job.titleFilled || job.bodyFilled ? "partial" : "failed", "timeout");
            return;
        }
        AccessibilityNodeInfo root = getRootInActiveWindow();
        if (root == null || root.getPackageName() == null || !job.pkg.contentEquals(root.getPackageName())) {
            retry();
            return;
        }
        List<AccessibilityNodeInfo> editable = new ArrayList<>();
        collectEditable(root, job.stopBefore, editable);
        if (editable.isEmpty()) {
            retry();
            return;
        }
        AccessibilityNodeInfo titleNode = match(editable, job.titleHints, job.titleIds);
        AccessibilityNodeInfo bodyNode = match(editable, job.bodyHints, job.bodyIds);
        if (titleNode == null && bodyNode == null) {
            if (editable.size() >= 2) {
                titleNode = editable.get(0);
                bodyNode = editable.get(1);
            } else {
                bodyNode = editable.get(0);
            }
        } else if (titleNode != null && bodyNode == null && editable.size() >= 2) {
            for (AccessibilityNodeInfo n : editable) {
                if (!n.equals(titleNode)) {
                    bodyNode = n;
                    break;
                }
            }
        } else if (bodyNode != null && titleNode == null && editable.size() >= 2) {
            for (AccessibilityNodeInfo n : editable) {
                if (!n.equals(bodyNode)) {
                    titleNode = n;
                    break;
                }
            }
        }
        if (titleNode != null && !job.titleFilled && !job.title.trim().isEmpty()) {
            if (nodeHas(titleNode, job) || setText(titleNode, job.title.trim())) job.titleFilled = true;
        }
        String body = job.bodyForFill();
        if (bodyNode != null && !job.bodyFilled && !body.isEmpty()) {
            if (nodeHas(bodyNode, job) || setText(bodyNode, body)) job.bodyFilled = true;
        }
        if (job.complete()) {
            report(job, "filled", "");
            return;
        }
        retry();
    }

    private void retry() {
        attempts++;
        if (attempts > 40) {
            FillJob job = FillJobStore.get();
            if (job != null) report(job, job.titleFilled || job.bodyFilled ? "partial" : "failed", "fields not found");
            return;
        }
        if (!scheduled) {
            scheduled = true;
            handler.postDelayed(this::attempt, 450);
        }
    }

    private void report(FillJob job, String status, String error) {
        attempts = 0;
        FillJobStore.clear(job);
        Map<String, Object> payload = new java.util.HashMap<>();
        payload.put("draftId", job.draftId);
        payload.put("status", status);
        if (!error.isEmpty()) payload.put("error", error);
        FillBridge.send("publish.fill.result", payload);
    }

    private void collectEditable(AccessibilityNodeInfo node, List<String> stopBefore, List<AccessibilityNodeInfo> out) {
        if (node == null) return;
        if (node.isEditable() && !matchesStopToken(node, stopBefore)) {
            out.add(node);
            return;
        }
        for (int i = 0; i < node.getChildCount(); i++) {
            collectEditable(node.getChild(i), stopBefore, out);
        }
    }

    private static boolean matchesStopToken(AccessibilityNodeInfo node, List<String> stopBefore) {
        if (stopBefore == null || stopBefore.isEmpty()) return false;
        String label = ((node.getText() != null ? node.getText() : "")
                + " " + (node.getContentDescription() != null ? node.getContentDescription() : ""))
                .trim().toLowerCase(Locale.ROOT);
        if (label.isEmpty()) return false;
        for (String stop : stopBefore) {
            if (!stop.isEmpty() && label.equals(stop)) return true;
        }
        return false;
    }

    private AccessibilityNodeInfo match(List<AccessibilityNodeInfo> nodes, List<String> hints, List<String> ids) {
        for (AccessibilityNodeInfo n : nodes) {
            String viewId = n.getViewIdResourceName();
            String hay = ((n.getHintText() != null ? n.getHintText() : "")
                    + " " + (n.getContentDescription() != null ? n.getContentDescription() : "")
                    + " " + (viewId == null ? "" : viewId)).toLowerCase(Locale.ROOT);
            for (String id : ids) {
                if (viewId != null && viewId.toLowerCase(Locale.ROOT).contains(id)) return n;
            }
            for (String hint : hints) {
                if (!hint.isEmpty() && hay.contains(hint)) return n;
            }
        }
        return null;
    }

    private boolean setText(AccessibilityNodeInfo node, String text) {
        Bundle args = new Bundle();
        args.putCharSequence(AccessibilityNodeInfo.ACTION_ARGUMENT_SET_TEXT_CHARSEQUENCE, text);
        boolean ok = node.performAction(AccessibilityNodeInfo.ACTION_SET_TEXT, args);
        if (ok && hasText(node, text)) return true;
        CharSequence existing = node.getText();
        if (existing != null && !existing.toString().trim().isEmpty() && !hasText(node, text)) {
            return true;
        }
        try {
            ClipboardManager cm = (ClipboardManager) getSystemService(Context.CLIPBOARD_SERVICE);
            cm.setPrimaryClip(ClipData.newPlainText("AirSend", text));
            node.performAction(AccessibilityNodeInfo.ACTION_FOCUS);
            boolean pasted = node.performAction(AccessibilityNodeInfo.ACTION_PASTE);
            return pasted || hasText(node, text);
        } catch (Exception e) {
            return false;
        }
    }

    private boolean nodeHas(AccessibilityNodeInfo node, FillJob job) {
        CharSequence cur = node.getText();
        if (cur == null) return false;
        String got = cur.toString().trim();
        if (got.isEmpty()) return false;
        CharSequence hint = node.getHintText();
        if (hint != null && got.equals(hint.toString().trim())) return false;
        for (String h : job.titleHints) if (got.equalsIgnoreCase(h)) return false;
        for (String h : job.bodyHints) if (got.equalsIgnoreCase(h)) return false;
        return true;
    }

    private boolean hasText(AccessibilityNodeInfo node, String text) {
        CharSequence cur = node.getText();
        if (cur == null) return false;
        String got = cur.toString().trim();
        String want = text.trim();
        return !got.isEmpty() && (got.equals(want) || want.startsWith(got) || got.startsWith(want));
    }
}
