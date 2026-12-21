# Respaldo y restauración

Un respaldo válido incluye **base de datos y archivos originales**. Respaldar solo PostgreSQL deja registros sin el documento intacto.

## Crear respaldo

```bash
cd ~/develop/go/expense-reconciler-go
make backup
```

Crea `backups/expense-AAAAMMDD-HHMMSS/` con `database.sql`, `files.tar.gz`, `manifest.txt` y `SHA256SUMS`. No copia `.env` ni secretos. Para copiarlo fuera del proyecto:

```bash
make backup BACKUP_EXTERNAL=/ruta/externa
```

La carpeta `backups/` contiene datos sensibles: no se sube a Git y debe copiarse a un destino externo protegido.

## Probar restauración sin tocar datos reales

```bash
make restore-test BACKUP=backups/expense-AAAAMMDD-HHMMSS
```

Verifica SHA-256, extrae los originales en una carpeta temporal y restaura la base en un contenedor PostgreSQL temporal aislado. Debe terminar en `PASS restauración aislada`. No escribe en la base ni en el volumen reales.

## Restauración real

Es destructiva y solo se hace con confirmación explícita. Antes crea un respaldo de seguridad del estado actual:

```bash
CONFIRMAR_RESTORE=si make restore BACKUP=backups/expense-AAAAMMDD-HHMMSS
```

Si falla a mitad, la app queda detenida a propósito para no operar sobre datos incompletos.
