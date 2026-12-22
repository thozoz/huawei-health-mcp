import android.app.UiAutomation;
import android.content.ClipData;
import android.os.IBinder;
import java.io.BufferedReader;
import java.io.File;
import java.io.InputStreamReader;
import java.lang.reflect.InvocationTargetException;
import java.lang.reflect.Method;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.util.Base64;
import java.util.concurrent.TimeoutException;

/**
 * Stays open on the phone and answers one line per request on stdin:
 * "dump" and "clip BASE64" give "ok BASE64" or "err message". The uiautomator
 * command starts a new Java VM for every dump, which takes seconds here.
 * Runs through app_process as the shell user, with uiautomator.jar on the class path.
 */
public class Helper {
    private static final File XML = new File("/data/local/tmp/kh-window.xml");
    private static UiAutomation automation;

    public static void main(String[] args) throws Exception {
        BufferedReader in = new BufferedReader(new InputStreamReader(System.in, StandardCharsets.US_ASCII));
        for (String line; (line = in.readLine()) != null; ) {
            String answer;
            try {
                byte[] out = line.startsWith("clip ") ? clip(line.substring(5)) : dump();
                answer = "ok " + Base64.getEncoder().encodeToString(out);
            } catch (Throwable e) {
                Throwable cause = e instanceof InvocationTargetException ? e.getCause() : e;
                answer = "err " + String.valueOf(cause).replaceAll("\\s+", " ");
            }
            System.out.println(answer);
            System.out.flush();
        }
        System.exit(0); // the UiAutomation thread would keep the process alive
    }

    private static byte[] dump() throws Exception {
        if (automation == null) {
            Class<?> c = Class.forName("com.android.uiautomator.core.UiAutomationShellWrapper");
            Object wrapper = c.getConstructor().newInstance();
            c.getMethod("connect").invoke(wrapper);
            c.getMethod("setCompressedLayoutHierarchy", boolean.class).invoke(wrapper, false);
            automation = (UiAutomation) c.getMethod("getUiAutomation").invoke(wrapper);
        }
        try {
            automation.waitForIdle(250, 2000);
        } catch (TimeoutException e) {
            // Something keeps moving; read the screen as it is.
        }
        automation.clearCache();
        Object root = automation.getRootInActiveWindow();
        if (root == null) {
            throw new IllegalStateException("no active window");
        }
        Files.deleteIfExists(XML.toPath());
        Class<?> global = Class.forName("android.hardware.display.DisplayManagerGlobal");
        Object info = global.getMethod("getDisplayInfo", int.class)
                .invoke(global.getMethod("getInstance").invoke(null), 0);
        Class.forName("com.android.uiautomator.core.AccessibilityNodeInfoDumper")
                .getMethod("dumpWindowToFile", Class.forName("android.view.accessibility.AccessibilityNodeInfo"),
                        File.class, int.class, int.class, int.class)
                .invoke(null, root, XML, field(info, "rotation"), field(info, "logicalWidth"), field(info, "logicalHeight"));
        return Files.readAllBytes(XML.toPath());
    }

    private static int field(Object o, String name) throws Exception {
        return o.getClass().getField(name).getInt(o);
    }

    private static byte[] clip(String base64) throws Exception {
        String text = new String(Base64.getDecoder().decode(base64), StandardCharsets.UTF_8);
        IBinder binder = (IBinder) Class.forName("android.os.ServiceManager")
                .getDeclaredMethod("getService", String.class).invoke(null, "clipboard");
        Object service = Class.forName("android.content.IClipboard$Stub")
                .getDeclaredMethod("asInterface", IBinder.class).invoke(null, binder);
        for (Method m : service.getClass().getMethods()) {
            // Android 14+: (clip, package, attributionTag, userId, deviceId)
            if (m.getName().equals("setPrimaryClip") && m.getParameterCount() == 5) {
                m.invoke(service, ClipData.newPlainText("", text), "com.android.shell", null, 0, 0);
                return new byte[0];
            }
        }
        throw new IllegalStateException("unsupported setPrimaryClip signature");
    }
}
