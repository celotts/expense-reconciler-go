CONCILIACIÓN DE GASTOS



Manual de usuario del sistema
Cómo registrar comprobantes, decir de dónde salió el dinero, conciliar contra el
banco y cerrar el mes con información limpia para contabilidad.



    Para quién es: la persona que sube tickets y facturas, quien revisa y aprueba, y quien concilia y cierra
    el periodo.

    Cómo usarlo: no hace falta leerlo todo. Busca tu pantalla en el contenido de la página 2 y sigue los
    pasos. Cada estado del sistema trae su motivo en español y qué hacer después.

    Versión del manual: 19 de diciembre de 2026. Los montos y nombres de la empresa demo son ejemplos de práctica, no datos
    reales.




Manual de usuario                                                                                                             1
Contenido

  3         Qué es el sistema y qué no es — alcance en una página

  4         Acceso y mapa de pantallas — entrar a la demo local

  5         Tablero — banco, caja y saldos de un vistazo

  6         Comprobantes: subir archivos — CFDI, PDF y fotos de tickets

  7         Captura manual — ticket sin archivo

  8         Origen del dinero — de dónde salió cada gasto

  9         Estados, hallazgos y duplicados — qué significa cada marca

  10        Movimientos — estado de cuenta en CSV o PDF

  11        Conciliación — ligar comprobante con movimiento

  12        Cierre del periodo y reverso — cerrar sin borrar historia

  13        Fuentes — saldos vivos de banco, caja, tarjeta y anticipos

  14        Auditoría y seguridad — eventos detectados

  15        Usuarios, roles y activación

  16        Errores frecuentes y reglas clave — antes de pedir ayuda



      Regla de oro. El documento original se guarda intacto, tal como se subió, junto a sus datos. Si algo no
      cuadra, el comprobante queda en Requiere revisión con el motivo escrito. Nada se aprueba en
      silencio.




Manual de usuario · Contenido                                                                                   2
3. Qué es el sistema y qué no es

Este sistema concilia gastos: recibe comprobantes (facturas CFDI y tickets), valida que los datos cuadren,
registra de dónde salió el dinero y los empareja con los movimientos del banco o de la caja. Al final entrega
información limpia a contabilidad.


   Sí hace                                                    No hace
        Guardar el original intacto junto a sus                  No es un sistema contable general ni un
        datos.                                                   ERP.
        Detectar duplicados, fechas fuera de                     No genera pólizas, balanza ni estados
        periodo y totales que no cuadran.                        financieros.
        Controlar banco, caja chica, tarjeta,                    No sustituye al contador: le entrega datos
        efectivo del empleado y anticipos.                       validados.
        Conciliar contra el estado de cuenta y                   No promete cero errores: lo que no cuadra
        cerrar el mes en orden.                                  queda marcado para revisión humana.
        Dejar auditoría de quién hizo qué y de
        eventos de seguridad.




La idea en tres pasos
 1. Comprobante. Se sube el archivo o se captura a mano, eligiendo el origen del dinero.
 2. Validación. El sistema revisa total, impuestos, fecha, duplicado y fondos. Si algo falla, lo dice con motivo.
 3. Conciliación y cierre. El gasto se liga con su movimiento y el periodo se cierra en secuencia.




Manual de usuario · Alcance                                                                                         3
4. Acceso y mapa de pantallas

Entrar a la versión local o demo
 1. Abre en el navegador la dirección que te dio el responsable. En la instalación local de práctica es
     http://localhost:8083 .
 2. Escribe tu usuario y contraseña. En la demo local usa el botón «Usar credenciales demo» si aparece.
 3. Confirma arriba que estás en la empresa correcta. En la demo verás Empresa Demo SA de CV y tu rol,
    por ejemplo Admin Demo · Administrador.


   ¿Necesitas cambiar de empresa? No hay selector de empresa dentro del sistema. Cierra sesión y
   vuelve a entrar con la cuenta de la otra empresa. Así nadie mezcla datos de dos empresas por
   accidente.


Mapa rápido

  Pantalla                        Para qué sirve

  Tablero                         Ver banco, caja y pendientes del periodo.

  Comprobantes                    Subir archivos, captura manual, ver hallazgos y duplicados.

  Movimientos                     Cargar el estado de cuenta (CSV o PDF) y ver sus cargos.

  Conciliación                    Emparejar comprobantes con movimientos.

  Cierre                          Pasar el periodo de abierto a en revisión y a cerrado.

  Fuentes                         Saldos de banco, caja, tarjeta y anticipos.

  Auditoría                       Historial y eventos de seguridad detectados.


Si una pantalla no aparece, tu rol no tiene ese permiso. Pide acceso al administrador; no uses la cuenta de otra persona.




Manual de usuario · Acceso                                                                                                  4
5. Tablero

El Tablero es la foto del periodo: cuánto hay en banco, cuánto en caja y qué falta por revisar o conciliar.
Revísalo al entrar y antes de cerrar el mes.

Qué mirar
    Banco: saldo según movimientos cargados y cuánto ya está comprobado. En la demo cuadra en
    $66,591.00.
    Caja chica: efectivo disponible y monto por reponer. En la demo: $4,330.00 en efectivo y $470.00 por
    reponer.
    Pendientes: comprobantes en revisión, duplicados y movimientos sin conciliar. Cada uno se abre desde
    su pantalla para ver el motivo.


   Ejemplo de lectura. Si caja dice «por reponer $470.00», significa que ya se comprobó gasto por ese
   monto con efectivo de la caja y toca reponerlo para volver al fondo completo. No es un error: es el
   control funcionando.


Antes de trabajar
 1. Confirma empresa y periodo (por ejemplo, Diciembre 2026).
 2. Si el banco no cuadra, revisa primero Movimientos: casi siempre falta cargar el estado de cuenta o hay un
    cargo sin comprobante.
 3. Si hay comprobantes en revisión, atiéndelos en Comprobantes antes de conciliar.




Manual de usuario · Tablero                                                                                     5
6. Comprobantes: subir archivos

En Comprobantes trabaja el lote del periodo. Arriba verás el lote, por ejemplo LOT-DEMO-BANCO ·
Diciembre 2026 · Abierto. Puedes buscar por emisor, folio, RFC o UUID y filtrar por estado.

Subir uno o varios archivos
 1. En «Subir comprobantes» elige los archivos. Se aceptan CFDI en XML, PDF y foto del ticket: JPG, PNG,
    HEIC, HEIF, AVIF, WEBP, TIFF, BMP y GIF.
 2. Elige «Origen del dinero para los archivos que subas». Este selector aplica a todos los archivos de esa
    subida; si unos salieron de caja y otros de banco, súbelos en dos tandas.
 3. Pulsa «Subir al lote» y espera a que cada archivo aparezca en la tabla con su estado.


   El original no se toca. El archivo se guarda intacto, byte por byte, junto a los datos leídos. Si el formato
   se convierte para poder leerlo, eso es solo una copia temporal: el original queda como llegó.



Cómo lee el sistema un ticket
    El TOTAL impreso es el ancla. Si el total ya incluye IVA, no se vuelve a sumar.
    Se suman todos los impuestos desglosados, por ejemplo IVA más IEPS.
    «AHORRASTE» y descuentos ya aplicados en el ticket son informativos, no se restan otra vez.
    Si subtotal más impuestos menos descuento no da el total impreso, queda en revisión con el motivo y el
    original al lado para comparar.




Manual de usuario · Comprobantes                                                                                  6
7. Captura manual (ticket sin archivo)

Cuando no hay archivo, usa «Captura manual (ticket sin archivo)». Está en Comprobantes, debajo de
«Subir al lote» y arriba de la tabla de originales. Si no la ves, despliega el título y baja un poco la página.




Figura 1. Captura manual. El selector de origen dice «de esta captura manual» para no confundirlo con el de la subida de archivos.


Pasos
 1. Elige «Origen del dinero de esta captura manual» y revisa el disponible que muestra.
 2. Llena emisor, RFC del emisor, fecha de emisión, folio, categoría y total en MXN.
 3. Si los tienes, agrega subtotal, impuestos, descuento, responsable, cuenta contable, centro de costo y
    descripción.
 4. Pulsa «Guardar comprobante» y busca la fila nueva en la tabla para ver su estado.


   Captura el total impreso tal cual. No sumes el IVA por tu cuenta si el ticket ya lo trae incluido.




Manual de usuario · Captura manual                                                                                                   7
8. Origen del dinero

Todo gasto responde una pregunta: ¿ese dinero de dónde salió? Por eso cada comprobante lleva una
fuente con saldo vivo. Hay tres selectores y cada uno dice para qué es: «para los archivos que subas», «de
esta captura manual» y, en el detalle, «de este comprobante».

  Fuente                    Qué pasa al registrar el gasto

  Banco                     Exige un movimiento del estado de cuenta. La factura no baja el saldo: lo baja el
                            cargo del banco y Conciliación los liga. Así no hay doble descuento.

  Caja chica                El efectivo baja al comprobar y crece el monto por reponer.

  Tarjeta con               Consume disponible hasta el límite.
  límite

  Anticipo                  Consume el anticipo entregado a esa persona.

  Efectivo del              Crea un monto por reembolsar a quien puso el dinero.
  empleado


Si no alcanzan los fondos
Si el gasto supera lo disponible en caja, anticipo o tarjeta con límite, no se aprueba: queda
  Requiere revisióny Pendiente , con el hallazgo de fondos insuficientes. Ejemplo probado en la demo:
gasto de $1,500.00 contra un anticipo de $1,000.00.




Figura 2. Gasto sin fondos suficientes: queda en revisión, no aprobado en silencio.

Qué hacer: corrige la fuente si te equivocaste, registra la reposición o el anticipo faltante, o pide aprobación a
quien corresponda según el motivo.




Manual de usuario · Origen del dinero                                                                                8
9. Estados, hallazgos y duplicados

  Estado                      Significa                            Qué sigue

    Pendiente                 Falta validar o aprobar.             Revisar y aprobar, o corregir.

    Validado                  Listo para conciliar.                Ligarlo en Conciliación.

    Requiere revisión         Algo no cuadró.                      Abrir «Ver hallazgos» o «Ver qué revisar».

    Conciliado                Ya emparejado con un movimiento.     Nada; queda en el cierre.


Hallazgos frecuentes
    Extemporáneo: el ticket es de otro mes. Puede aprobarse con motivo; el mes ya cerrado no se toca.
    Fecha futura o faltante, o de un ejercicio anterior.
    CFDI cancelado o PPD sin complemento de pago.
    Totales que no cuadran o falta un dato, por ejemplo el RFC.
    Sin fondos en la fuente elegida.

Duplicados
Si subes algo que ya existe, se marca duplicado: no sale en la tabla principal y no suma. Vive en «Ver
duplicados» y el original lleva la marca «Tiene N duplicado(s)». En la tabla solo van originales, con su total
sin duplicados.


   ¿No es duplicado? Si de verdad son dos gastos distintos, en «Ver duplicados» o en el detalle usa «No
   es duplicado» y escribe el motivo. Lo decide solo el administrador, y nadie decide lo suyo; el contador puede solicitarlo, no decidirlo. Si
   se aprueba, regresa a Originales y vuelve a sumar.


En Ver abres el detalle básico y avanzado: datos, original grande al lado, fuente y hallazgos. Compara
siempre contra el original antes de corregir.




Manual de usuario · Estados y duplicados                                                                         9
10. Movimientos

En Movimientos cargas el estado de cuenta del periodo. Sin movimientos no hay conciliación bancaria: el
banco exige su cargo.

Cargar el estado de cuenta
 1. Descarga del banco el estado en CSV o PDF del periodo que estás trabajando.
 2. En Movimientos, elige el archivo y cárgalo.
 3. Revisa que los cargos aparezcan con fecha, concepto y monto, y que el saldo coincida con el estado.


    Si el PDF de tu banco no se lee: usa el CSV del mismo periodo como camino seguro y reporta el error
    tal como se ve en pantalla, el banco y el tipo de PDF. No compartas el estado de cuenta completo para
    reportar el problema.



Leer la pantalla
    Cada movimiento dice si ya está conciliado o sigue libre.
    Un cargo sin comprobante es gasto por comprobar: busca primero en Comprobantes por monto y fecha.
    Un comprobante de banco sin movimiento todavía no descuenta saldo: espera su cargo para ligarse.

No edites el CSV a mano para «que cuadre». Si un monto viene mal del banco, se aclara con el banco y se deja nota; el sistema debe
reflejar el estado real.




Manual de usuario · Movimientos                                                                                                  10
11. Conciliación

Conciliar es decir: este comprobante corresponde a este cargo. En Conciliación emparejas comprobantes
validados con movimientos libres, normalmente del mismo monto y fecha cercana.

Pasos
 1. Entra a Conciliación y revisa la diferencia del periodo.
 2. Elige un comprobante validado y el movimiento que le corresponde.
 3. Confirma la liga. El comprobante pasa a     Conciliado     y el movimiento deja de estar libre.

 4. Repite hasta que la diferencia llegue a $0.00 o hasta que cada diferencia tenga explicación escrita.


   Sin doble descuento. La factura por sí sola no baja el saldo bancario. Lo baja el cargo del estado de
   cuenta; la conciliación solo los liga. Por eso un gasto de banco sin movimiento no mueve el saldo
   todavía.


Si no encuentras la pareja
    Busca por monto exacto en Comprobantes y en Movimientos.
    Revisa si el comprobante quedó en revisión o como duplicado: así no se puede conciliar.
    Revisa la fuente: un gasto de caja no se concilia contra el banco.
    Si el cargo es comisión o interés sin ticket, déjalo identificado según el criterio de tu contador; no inventes
    un comprobante.




Manual de usuario · Conciliación                                                                                  11
12. Cierre del periodo y reverso

El periodo avanza en orden y no se salta pasos: abierto → en revisión → cerrado. Cada paso deja saldos
de control que se arrastran al siguiente periodo.

Antes de cerrar
    Comprobantes en revisión atendidos o con motivo aceptado.
    Duplicados revisados: no suman, pero deben estar explicados.
    Movimientos cargados y conciliación en $0.00 o con diferencias explicadas.
    Caja con su por reponer claro y anticipos comprobados o identificados.

Corregir sin borrar: el reverso
Si después del cierre aparece un error, no se borra ni se reescribe la historia. Desde el detalle del
comprobante se usa «Crear reverso»: nace un movimiento contrario, trazable, que compensa el original. El
reverso no se autoaprueba: el contador lo solicita y solo el administrador lo decide.


   Extemporáneo después del cierre. Un ticket de noviembre que llega en diciembre se registra en
   diciembre como extemporáneo aprobado con motivo. El mes cerrado queda intacto.


El cierre anual del proceso se hace solo cuando todos los periodos del año están cerrados en secuencia.




Manual de usuario · Cierre y reverso                                                                       12
13. Fuentes

En Fuentes ves los saldos vivos de cada origen de dinero. Es la misma información que muestran los
selectores al registrar un gasto, para que elijas con el disponible a la vista.

  Fuente                        Saldo que debes vigilar

  Banco principal               Disponible según movimientos; lo comprobado y lo en tránsito.

  Caja chica                    Efectivo en caja y monto por reponer.

  Tarjeta                       Disponible contra el límite.

  Anticipo por persona          Cuánto le queda por comprobar a cada quien.

  Efectivo del empleado         Cuánto se le debe reembolsar.


En la demo de práctica verás, por ejemplo: banco $66,591.00, caja $4,330.00 con $470.00 por reponer, tarjeta
disponible $20,000.00 y anticipo de Luis Demo $1,000.00.


   Si un saldo se ve mal, no lo «ajustes» registrando un gasto falso. Revisa primero la fuente del último
   comprobante: la causa más común es haber elegido banco en vez de anticipo o caja. Corrige la fuente
   en el detalle, con el selector «de este comprobante», si tu rol lo permite.




Manual de usuario · Fuentes                                                                                 13
14. Auditoría y seguridad

En Auditoría queda el historial del trabajo y, en «Eventos de seguridad detectados», los intentos
sospechosos que el sistema rechazó y registró.

Qué se detecta
    Intentos de inicio de sesión fallidos y exceso de intentos: tras varios fallos seguidos, el acceso se frena
    temporalmente con un aviso claro.
    Tokens alterados o vencidos y accesos sin sesión.
    Intentos de ver datos de otra empresa o de un registro que no existe: la respuesta es «no encontrado», sin
    filtrar información.
    Acciones sin el rol necesario.
    Datos maliciosos en búsquedas o formularios, archivos rechazados y envíos demasiado grandes.


   Qué hacer si ves eventos. Si reconoces la actividad (por ejemplo, tú mismo probando), déjala
   registrada. Si no la reconoces, avisa al administrador el mismo día, cambia tu contraseña y no
   compartas tu cuenta. Nunca pegues contraseñas ni archivos de configuración en chats o correos.



Buenas prácticas
    Cada persona con su propia cuenta; nadie aprueba lo suyo.
    Cierra sesión al terminar, sobre todo en equipos compartidos.
    La demo local es solo para practicar: no cargues datos reales de clientes en ella.




Manual de usuario · Auditoría y seguridad                                                                         14
15. Usuarios, roles y activación

Roles en el trabajo diario

  Rol                                 Normalmente puede

  Administrador                       Configurar la empresa, usuarios y fuentes; único que decide aprobaciones, «No es duplicado», reversos y muestra.

  Contador                            Conciliar, cerrar y exportar; solicita «No es duplicado» y reversos, no decide aprobaciones.

  Capturista / empleado               Subir y capturar sus comprobantes y atender sus hallazgos.


La regla que cruza todos los roles: nadie decide lo suyo. Quien sube un comprobante no aprueba su propio
«No es duplicado» ni su propio reverso.

Funciones que se activan por configuración
Algunas funciones vienen construidas pero apagadas, y se encienden por cliente en la configuración del
servidor, no con un botón en pantalla: validación con el SAT, verificación en dos pasos (MFA), conexión segura
HTTPS y respaldos.

    Pídelas al responsable técnico; no busques un interruptor en el menú, porque no existe.
    La verificación en dos pasos se activa solo después de que cada usuario la haya registrado; activarla
    antes dejaría gente fuera.
    Antes de trabajar con datos reales de un cliente debe haber respaldo probado y términos de privacidad
    claros.




Manual de usuario · Usuarios y activación                                                                    15
16. Errores frecuentes y reglas clave

  Problema                               Qué revisar primero

  No veo captura manual                  Está en Comprobantes, debajo de «Subir al lote». Despliega el título y
                                         baja la página.

  No veo el selector de origen           Hay tres, cada uno con su etiqueta. El de captura manual está dentro del
                                         formulario desplegado.

  Mi gasto quedó en revisión             Abre «Ver hallazgos»: ahí está el motivo. El más común es sin fondos en
                                         la fuente elegida.

  Subí un ticket y no aparece            Probablemente es duplicado: búscalo en «Ver duplicados». No suma dos
                                         veces.

  El banco no baja con mi                Es correcto: baja con el cargo del estado de cuenta. Carga Movimientos y
  factura                                concilia.

  El PDF del banco no se lee             Usa el CSV del periodo y reporta error en pantalla, banco y tipo de PDF.

  No puedo entrar tras varios            Es el freno de seguridad. Espera unos minutos y verifica tu contraseña.
  intentos


Reglas que no se negocian
    Original intacto; total impreso como ancla; IVA ya incluido no se suma otra vez.
    Cada gasto con origen del dinero y fondos suficientes, o queda en revisión.
    Duplicados fuera de la tabla principal y sin sumar.
    Extemporáneo con motivo; mes cerrado no se reescribe, se corrige con reverso.
    Este sistema concilia gastos y entrega información limpia a contabilidad. No es ERP, no es contabilidad
    general y no certifica cero errores: marca lo que no cuadra para que una persona lo resuelva.


   Checklist de fin de mes. Tablero revisado · hallazgos atendidos · duplicados explicados · movimientos
   cargados · conciliación en $0.00 o diferencias explicadas · caja por reponer clara · periodo en revisión y
   luego cerrado.




Manual de usuario · Errores frecuentes                                                                              16

Piloto y salida (solo administrador y contador)
    En el menú Piloto y salida está el checklist del piloto calculado con
    tus datos, el paquete de salida completo (ZIP) y el diagnóstico seguro
    para soporte. El paquete trae los originales intactos verificados por
    huella SHA-256, los datos en CSV y Excel, el manifiesto con cada
    excluido y su motivo, y la auditoría reciente. También puedes bajar el
    paquete de un solo lote desde Lotes, en el detalle del lote.

    Salida fácil: el paquete es tuyo. Con los CSV/Excel y los originales
    puedes seguir en tu sistema contable o con otro proveedor sin pedir
    los datos. No trae contraseñas ni secretos y no sustituye el respaldo
    completo de base de datos + originales.

    Si algo falla, manda a soporte el diagnóstico seguro y la captura de
    la pantalla exacta. Nunca mandes tu archivo de configuración ni
    contraseñas: el diagnóstico no los necesita.

Puesta en marcha, resumen y lote seguro
    En el Panel está «Puesta en marcha y operación»: avance calculado con
    tus datos reales (empresa, equipo, fuentes, lote, comprobantes,
    movimientos, conciliación, aprobaciones y cierre), con la siguiente
    acción y el responsable de cada paso. Si solo hay un administrador,
    avisa en atención: conviene un segundo para que nadie apruebe lo suyo.
    Ahí mismo están los límites claros del producto.

    Administrador y contador ven además «Resumen de operación y
    recordatorios»: cuántas decisiones esperan al administrador, de qué
    tipo, cuánto llevan esperando y qué puede preparar el contador. El
    contador prepara, concilia, cierra y exporta, pero no decide: solo el
    administrador aprueba o rechaza, con motivo y auditoría. Los
    recordatorios son solo en la app al entrar; no llega correo ni
    WhatsApp automático.

    En Aprobaciones pendientes la cola viene en orden de prioridad:
    bloqueos (sin fondos, reverso, no duplicado) y lo más viejo primero.
    El lote seguro permite aprobar hasta 20 gastos por aprobar puros y
    ajenos de una vez, con motivo común; cada uno se revalida igual que
    si lo aprobaras solo, y si uno no es elegible no se aprueba ninguno.
    Extemporáneos, sin fondos, no duplicado y reversos se deciden uno
    por uno, viendo el comprobante.
