import android.content.ClipData;
import android.os.IBinder;
import java.lang.reflect.InvocationTargetException;
import java.lang.reflect.Method;
import java.nio.charset.StandardCharsets;

/** Puts UTF-8 text from stdin on the clipboard. Runs through app_process as the shell user. */
public class Clip {
    private static final String PKG = "com.android.shell";

    public static void main(String[] args) throws Exception {
        String text = new String(System.in.readAllBytes(), StandardCharsets.UTF_8);
        ClipData clip = ClipData.newPlainText("", text);
        IBinder binder = (IBinder) Class.forName("android.os.ServiceManager")
                .getDeclaredMethod("getService", String.class).invoke(null, "clipboard");
        Object service = Class.forName("android.content.IClipboard$Stub")
                .getDeclaredMethod("asInterface", IBinder.class).invoke(null, binder);
        for (Method m : service.getClass().getMethods()) {
            // Android 14+: (clip, package, attributionTag, userId, deviceId)
            if (m.getName().equals("setPrimaryClip") && m.getParameterCount() == 5) {
                try {
                    m.invoke(service, clip, PKG, null, 0, 0);
                } catch (InvocationTargetException e) {
                    System.err.println("clip: " + e.getCause());
                    System.exit(1);
                }
                System.out.println("ok");
                return;
            }
        }
        System.err.println("clip: unsupported setPrimaryClip signature");
        System.exit(1);
    }
}
