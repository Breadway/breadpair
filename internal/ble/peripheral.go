package ble

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/godbus/dbus/v5"
)

// The laptop is the peripheral. Android suspends an app's scans while the
// screen is off, but it keeps a pending connection to a known address, so the
// phone waits for this advertisement instead of the other way round.
const (
	LinkService = "8a6e1b20-7c4d-4e2a-9f31-b6d0a4c85e17"
	// LinkUp carries chunks from the phone, written with a response.
	LinkUp = "8a6e1b21-7c4d-4e2a-9f31-b6d0a4c85e17"
	// LinkDown carries chunks to the phone, as indications.
	LinkDown = "8a6e1b22-7c4d-4e2a-9f31-b6d0a4c85e17"

	advertInterval = 100 // ms

	bluez       = "org.bluez"
	gattManager = "org.bluez.GattManager1"
	adManager   = "org.bluez.LEAdvertisingManager1"
	serviceIfc  = "org.bluez.GattService1"
	charIfc     = "org.bluez.GattCharacteristic1"
	advertIfc   = "org.bluez.LEAdvertisement1"
	deviceIfc   = "org.bluez.Device1"
	propsIfc    = "org.freedesktop.DBus.Properties"

	rootPath    = dbus.ObjectPath("/dev/breadway/breadpair")
	servicePath = rootPath + "/service0"
	upPath      = servicePath + "/up"
	downPath    = servicePath + "/down"
	advertPath  = rootPath + "/advert0"
)

// Handler receives link traffic. Device is the BlueZ object path. Calls arrive
// one at a time.
type Handler interface {
	// Chunk is one write from the phone. An error disconnects it.
	Chunk(device string, mtu int, data []byte) error
	// Gone reports that a device disconnected.
	Gone(device string)
}

// Peripheral is the registered GATT service.
type Peripheral struct {
	bus     *dbus.Conn
	adapter dbus.BusObject
	handler Handler

	calls     sync.Mutex // serialises Handler
	sending   sync.Mutex
	confirmed chan struct{}

	mu          sync.Mutex
	advertising bool
}

// Serve registers the service with BlueZ. It does not advertise yet.
func Serve(ctx context.Context, adapter string, h Handler) (*Peripheral, error) {
	bus, err := dbus.ConnectSystemBus()
	if err != nil {
		return nil, fmt.Errorf("system bus: %w", err)
	}
	p := &Peripheral{
		bus:       bus,
		adapter:   bus.Object(bluez, dbus.ObjectPath("/org/bluez/"+adapter)),
		handler:   h,
		confirmed: make(chan struct{}, 1),
	}
	if err := p.register(ctx); err != nil {
		bus.Close()
		return nil, err
	}
	return p, nil
}

func (p *Peripheral) register(ctx context.Context) error {
	for _, e := range []struct {
		v    any
		path dbus.ObjectPath
		ifc  string
	}{
		{application{}, rootPath, "org.freedesktop.DBus.ObjectManager"},
		{up{p}, upPath, charIfc},
		{down{p}, downPath, charIfc},
		{advert{}, advertPath, advertIfc},
		{advert{}, advertPath, propsIfc},
	} {
		if err := p.bus.Export(e.v, e.path, e.ifc); err != nil {
			return err
		}
	}
	if err := p.bus.AddMatchSignal(
		dbus.WithMatchSender(bluez),
		dbus.WithMatchInterface(propsIfc),
		dbus.WithMatchMember("PropertiesChanged"),
		dbus.WithMatchArg(0, deviceIfc),
	); err != nil {
		return err
	}
	signals := make(chan *dbus.Signal, 32)
	p.bus.Signal(signals)
	go p.watch(signals)

	call := p.adapter.CallWithContext(ctx, gattManager+".RegisterApplication", 0, rootPath, map[string]dbus.Variant{})
	if call.Err != nil {
		return fmt.Errorf("register the Bluetooth service: %w (is Bluetooth on?)", call.Err)
	}
	return nil
}

func (p *Peripheral) watch(signals <-chan *dbus.Signal) {
	for s := range signals {
		if len(s.Body) < 2 {
			continue
		}
		changed, ok := s.Body[1].(map[string]dbus.Variant)
		if !ok {
			continue
		}
		if up, ok := changed["Connected"].Value().(bool); ok && !up {
			p.calls.Lock()
			p.handler.Gone(string(s.Path))
			p.calls.Unlock()
		}
	}
}

// Advertise starts or stops the advertisement. Repeating a state is harmless.
func (p *Peripheral) Advertise(ctx context.Context, on bool) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if on == p.advertising {
		return nil
	}
	var call *dbus.Call
	if on {
		call = p.adapter.CallWithContext(ctx, adManager+".RegisterAdvertisement", 0, advertPath, map[string]dbus.Variant{})
	} else {
		call = p.adapter.CallWithContext(ctx, adManager+".UnregisterAdvertisement", 0, advertPath)
	}
	if call.Err != nil {
		return fmt.Errorf("Bluetooth advertisement: %w", call.Err)
	}
	p.advertising = on
	return nil
}

// Send indicates one chunk and waits until the phone confirms it.
func (p *Peripheral) Send(ctx context.Context, chunk []byte) error {
	p.sending.Lock()
	defer p.sending.Unlock()
	select {
	case <-p.confirmed:
	default:
	}
	err := p.bus.Emit(downPath, propsIfc+".PropertiesChanged", charIfc,
		map[string]dbus.Variant{"Value": dbus.MakeVariant(chunk)}, []string{})
	if err != nil {
		return err
	}
	timer := time.NewTimer(10 * time.Second)
	defer timer.Stop()
	select {
	case <-p.confirmed:
		return nil
	case <-timer.C:
		return errors.New("the phone did not confirm a message")
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Disconnect drops one device.
func (p *Peripheral) Disconnect(device string) error {
	return p.bus.Object(bluez, dbus.ObjectPath(device)).Call(deviceIfc+".Disconnect", 0).Err
}

// Close unregisters everything: BlueZ drops the service with the connection.
func (p *Peripheral) Close() error { return p.bus.Close() }

type application struct{}

func (application) GetManagedObjects() (map[dbus.ObjectPath]map[string]map[string]dbus.Variant, *dbus.Error) {
	char := func(uuid string, flags ...string) map[string]map[string]dbus.Variant {
		return map[string]map[string]dbus.Variant{charIfc: {
			"UUID":    dbus.MakeVariant(uuid),
			"Service": dbus.MakeVariant(servicePath),
			"Flags":   dbus.MakeVariant(flags),
		}}
	}
	return map[dbus.ObjectPath]map[string]map[string]dbus.Variant{
		servicePath: {serviceIfc: {
			"UUID":    dbus.MakeVariant(LinkService),
			"Primary": dbus.MakeVariant(true),
		}},
		upPath:   char(LinkUp, "write"),
		downPath: char(LinkDown, "indicate"),
	}, nil
}

type up struct{ p *Peripheral }

func (u up) WriteValue(value []byte, options map[string]dbus.Variant) *dbus.Error {
	device, _ := options["device"].Value().(dbus.ObjectPath)
	mtu, _ := options["mtu"].Value().(uint16)
	u.p.calls.Lock()
	err := u.p.handler.Chunk(string(device), int(mtu), value)
	u.p.calls.Unlock()
	if err != nil {
		go u.p.Disconnect(string(device))
		return dbus.NewError("org.bluez.Error.Failed", []any{err.Error()})
	}
	return nil
}

type down struct{ p *Peripheral }

func (down) StartNotify() *dbus.Error { return nil }
func (down) StopNotify() *dbus.Error  { return nil }

func (d down) Confirm() *dbus.Error {
	select {
	case d.p.confirmed <- struct{}{}:
	default:
	}
	return nil
}

type advert struct{}

func (advert) Release() *dbus.Error { return nil }

func (advert) GetAll(string) (map[string]dbus.Variant, *dbus.Error) {
	return map[string]dbus.Variant{
		"Type":         dbus.MakeVariant("peripheral"),
		"ServiceUUIDs": dbus.MakeVariant([]string{LinkService}),
		"MinInterval":  dbus.MakeVariant(uint32(advertInterval)),
		"MaxInterval":  dbus.MakeVariant(uint32(advertInterval)),
	}, nil
}
