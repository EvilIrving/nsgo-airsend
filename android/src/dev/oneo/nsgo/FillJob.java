package dev.oneo.nsgo;

import java.util.ArrayList;
import java.util.List;
import java.util.Locale;
import java.util.Map;

/** One pending auto-fill job shared between the host handler and the accessibility service. */
final class FillJob {
    final String draftId;
    final String target;
    final String pkg;
    final String title;
    final String body;
    final List<String> tags;
    final List<String> titleHints;
    final List<String> bodyHints;
    final List<String> titleIds;
    final List<String> bodyIds;
    final List<String> stopBefore;
    final long deadline;
    boolean titleFilled;
    boolean bodyFilled;

    FillJob(String draftId, String target, String pkg, String title, String body,
            List<String> tags, Map<?, ?> rules) {
        this.draftId = draftId;
        this.target = target;
        this.pkg = pkg;
        this.title = title;
        this.body = body;
        this.tags = tags;
        this.titleHints = strings(rules, "titleHints");
        this.bodyHints = strings(rules, "bodyHints");
        this.titleIds = strings(rules, "titleIds");
        this.bodyIds = strings(rules, "bodyIds");
        this.stopBefore = strings(rules, "stopBefore");
        this.deadline = System.currentTimeMillis() + 20_000;
    }

    String bodyForFill() {
        return bodyWithTags();
    }

    String bodyWithTags() {
        StringBuilder sb = new StringBuilder(body == null ? "" : body.trim());
        for (String raw : tags) {
            String t = raw.trim();
            while (t.startsWith("#")) t = t.substring(1).trim();
            if (t.isEmpty()) continue;
            if (sb.length() > 0) sb.append('\n');
            sb.append('#').append(t);
        }
        return sb.toString();
    }

    boolean complete() {
        boolean titleDone = title == null || title.trim().isEmpty() || titleFilled;
        boolean bodyDone = bodyForFill().isEmpty() || bodyFilled;
        return titleDone && bodyDone;
    }

    private static List<String> strings(Map<?, ?> rules, String key) {
        List<String> out = new ArrayList<>();
        if (rules == null) return out;
        Object v = rules.get(key);
        if (v instanceof List<?> list) {
            for (Object item : list) {
                if (item != null) out.add(item.toString().toLowerCase(Locale.ROOT));
            }
        }
        return out;
    }
}

/** Holds the single active fill job. */
final class FillJobStore {
    private static FillJob current;

    private FillJobStore() {}

    static synchronized void set(FillJob job) {
        current = job;
    }

    static synchronized FillJob get() {
        return current;
    }

    static synchronized void clear(FillJob job) {
        if (current == job) current = null;
    }
}
