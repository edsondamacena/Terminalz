package br.edson.openterminal;

import android.app.Notification;
import android.app.NotificationChannel;
import android.app.NotificationManager;
import android.app.PendingIntent;
import android.app.Service;
import android.content.Context;
import android.content.Intent;
import android.content.pm.ServiceInfo;
import android.os.Build;
import android.os.IBinder;

/**
 * Mantém as conexões SSH vivas com o app em segundo plano. Sem um serviço em primeiro plano, o
 * Android (e o HyperOS/MIUI, que congela o app ~5 s depois de sair e ainda corta a rede dele)
 * deixa o núcleo parado: o servidor não recebe resposta e derruba a sessão. Visto no log de um
 * Xiaomi com HyperOS: "delayFreeze reason=tobg" seguido de "iso uid … true" e "frozen … PACKET".
 */
public class SessionService extends Service {
    private static final String CHANNEL = "sessions";
    private static final int ID = 2;
    static final String ACTION_QUIT = "br.edson.openterminal.QUIT";

    static void start(Context c) {
        try {
            c.startForegroundService(new Intent(c, SessionService.class));
        } catch (RuntimeException ignored) {
            // Android recusou (ex.: início em segundo plano proibido): as sessões seguem como antes.
        }
    }

    static void stop(Context c) {
        c.stopService(new Intent(c, SessionService.class));
    }

    @Override
    public int onStartCommand(Intent intent, int flags, int startId) {
        if (intent != null && ACTION_QUIT.equals(intent.getAction())) {
            // "Encerrar": fecha o núcleo (e com ele as conexões) e o app.
            stopForeground(STOP_FOREGROUND_REMOVE);
            stopSelf();
            MainActivity.quitFromNotification();
            return START_NOT_STICKY;
        }
        NotificationManager nm = getSystemService(NotificationManager.class);
        if (nm != null && nm.getNotificationChannel(CHANNEL) == null) {
            NotificationChannel ch = new NotificationChannel(CHANNEL, "Conexões em segundo plano", NotificationManager.IMPORTANCE_LOW);
            ch.setDescription("Mantém as conexões SSH abertas enquanto o OpenTerminal está minimizado");
            ch.setShowBadge(false);
            nm.createNotificationChannel(ch);
        }
        int immutable = PendingIntent.FLAG_IMMUTABLE | PendingIntent.FLAG_UPDATE_CURRENT;
        Intent open = new Intent(this, MainActivity.class)
                .setAction(Intent.ACTION_MAIN)
                .addCategory(Intent.CATEGORY_LAUNCHER)
                .addFlags(Intent.FLAG_ACTIVITY_NEW_TASK);
        PendingIntent tap = PendingIntent.getActivity(this, 0, open, immutable);
        PendingIntent quit = PendingIntent.getService(this, 1,
                new Intent(this, SessionService.class).setAction(ACTION_QUIT), immutable);
        Notification n = new Notification.Builder(this, CHANNEL)
                .setSmallIcon(R.mipmap.ic_launcher)
                .setContentTitle("OpenTerminal")
                .setContentText("Ativo · as conexões continuam abertas em segundo plano")
                .setContentIntent(tap)
                .addAction(new Notification.Action.Builder(null, "Encerrar", quit).build())
                .setOngoing(true)
                .setShowWhen(false)
                .build();
        if (Build.VERSION.SDK_INT >= 34) {
            startForeground(ID, n, ServiceInfo.FOREGROUND_SERVICE_TYPE_SPECIAL_USE);
        } else {
            startForeground(ID, n);
        }
        return START_NOT_STICKY;
    }

    @Override
    public void onTaskRemoved(Intent rootIntent) {
        // O usuário fechou o app na tela de recentes: não fica notificação órfã.
        stopSelf();
        super.onTaskRemoved(rootIntent);
    }

    @Override
    public IBinder onBind(Intent intent) {
        return null;
    }
}
