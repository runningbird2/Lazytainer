package main

import (
	"context"
	"flag"
	"io"
	"log"
	"os"
	"strconv"
	"strings"

	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/client"
	// Added for command-line flag parsing. These flags allow an operator to
	// stop or start a group on demand via `docker exec`. Without these flags,
	// lazytainer only runs its background watcher loops.
)

// log := logger()
var infoLogger *log.Logger
var debugLogger *log.Logger
var dockerClient *client.Client
var ipv6Enabled bool
var ipv4Enabled bool

func main() {
	flags := log.LstdFlags | log.Lshortfile
	infoLogger = log.New(os.Stdout, "INFO: ", flags)
	debugLogger = log.New(os.Stdout, "DEBUG: ", flags)
	debugLogger.Println("Starting Lazytainer")

	// if the verbose flag isn't set to true, don't log debug logs
	verbose, verboseFlagSet := os.LookupEnv("VERBOSE")
	if !verboseFlagSet || strings.ToLower(verbose) != "true" {
		debugLogger.SetOutput(io.Discard)
	}

	// if the IPV6_DISABLED flag isn't set to true, leave ipv6 enabled
	envIpv6, existsEnvDisableIpv6 := os.LookupEnv("IPV6_DISABLED")
	if existsEnvDisableIpv6 && strings.ToLower(envIpv6) != "true" {
		ipv6Enabled = true
	} else {
		ipv6Enabled = false
	}

	// if the IPV4_DISABLED flag isn't set to true, leave ipv4 enabled
	envIpv4, existsEnvDisableIpv4 := os.LookupEnv("IPV4_DISABLED")
	if existsEnvDisableIpv4 && strings.ToLower(envIpv4) != "true" {
		ipv4Enabled = true
	} else {
		ipv4Enabled = false
	}

	// ---------------------------------------------------------------------
	// CLI flags for controlling groups
	//
	// Lazytainer can be invoked with command line flags to stop or start a
	// group on demand. This is useful when external scripts need to instruct
	// lazytainer to put a group to sleep or wake it up, rather than calling
	// `docker stop` directly. Multiple groups can be specified by comma separating
	// their names.
	stopGroupFlag := flag.String("stop-group", "", "Comma-separated list of group names to stop and exit")
	startGroupFlag := flag.String("start-group", "", "Comma-separated list of group names to start and exit")
	flag.Parse()

	// Build the group configuration from labels once. This call also initializes
	// the docker client and finds the lazytainer container.
	groups := configureFromLabels()

	// If any control flags are set, perform the requested action(s) and exit.
	if *stopGroupFlag != "" || *startGroupFlag != "" {
		if *stopGroupFlag != "" {
			for _, name := range strings.Split(*stopGroupFlag, ",") {
				name = strings.TrimSpace(name)
				if group, ok := groups[name]; ok {
					group.stopContainers()
				} else {
					infoLogger.Println("group", name, "not found")
				}
			}
		}
		if *startGroupFlag != "" {
			for _, name := range strings.Split(*startGroupFlag, ",") {
				name = strings.TrimSpace(name)
				if group, ok := groups[name]; ok {
					group.startContainers()
				} else {
					infoLogger.Println("group", name, "not found")
				}
			}
		}
		return
	}

	// No control flags given: run in normal mode. Launch a goroutine per group
	// that monitors network activity and stops/starts containers as needed.
	for _, v := range groups {
		go v.MainLoop()
	}

	// a caseless select functions as an infinite sleep. Using that here since the group loops are all that really matters from here on
	select {}
}

func configureFromLabels() map[string]LazyGroup {
	container_id, err := os.Hostname()
	check(err)

	dockerClient, err = client.NewClientWithOpts(client.FromEnv)
	check(err)

	//negotiate API version to prevent "client version is too new" error
	dockerClient.NegotiateAPIVersion(context.Background())

	containers, err := dockerClient.ContainerList(context.Background(), container.ListOptions{All: true})
	check(err)

	// Figure out which container we are currently running in
	var thisLazytainer container.Summary
	for c := range containers {
		thisContainer := containers[c]
		// Only further investigate those which are running lazytainer
		if containers[c].Command != "./app/lazytainer" {
			continue
		}

		if strings.HasPrefix(thisContainer.ID, container_id) {
			// if the hostname matches, that's the one
			thisLazytainer = thisContainer
			break
		} else if strings.HasPrefix(thisContainer.HostConfig.NetworkMode, "container:"+container_id) {
			// otherwise, if the network mode matches the hostname, that's the one
			thisLazytainer = thisContainer
			break
		}
	}

	// this should never happen
	if thisLazytainer.ID == "" {
		panic("Could not determine container ID of lazytainer")
	}

	groups := make(map[string]LazyGroup)
	labels := thisLazytainer.Labels

	// iterate through labels, building out config for each group
	prefix := "lazytainer.group."
	for label := range labels {
		if strings.HasPrefix(label, prefix) {
			splitLabelValue := strings.Split(label, ".")
			groupName := splitLabelValue[2]

			// check map to see if group is already created
			_, exists := groups[groupName]
			if exists {
				continue
			}

			// required parameters

			// configure ports
			var ports []uint16
			for _, v := range strings.Split(labels[prefix+groupName+".ports"], ",") {
				val, err := strconv.Atoi(v)
				check(err)
				ports = append(ports, uint16(val))
			}

			// optional parameters

			// configure inactiveTimeout
			inactiveTimeout := uint16(30)
			disableInactivity := false
			labelValueAsString, exists := labels[prefix+groupName+".inactiveTimeout"]
			if exists {
				val, err := strconv.Atoi(strings.TrimSpace(labelValueAsString))
				check(err)
				if val < 0 {
					disableInactivity = true
				} else {
					inactiveTimeout = uint16(val)
				}
			} else {
				debugLogger.Println("Using default timeout of 30 because " + prefix + groupName + ".inactiveTimeout was not set")
			}

			// configure minPacketThreshold
			minPacketThreshold := uint16(30)
			labelValueAsString, exists = labels[prefix+groupName+".minPacketThreshold"]
			if exists {
				val, err := strconv.Atoi(labelValueAsString)
				check(err)
				minPacketThreshold = uint16(val)
			} else {
				debugLogger.Println("Using default threshold of 30 because " + prefix + groupName + ".minPacketThreshold was not set")
			}

			// configure ignoreActiveClients
			ignoreActiveClients := false
			labelValueAsString, exists = labels[prefix+groupName+".ignoreActiveClients"]
			if exists {
				val, err := strconv.ParseBool(strings.TrimSpace(labelValueAsString))
				check(err)
				ignoreActiveClients = val
			} else {
				debugLogger.Println("Using default ignoreActiveClients of false because " + prefix + groupName + ".ignoreActiveClients was not set")
			}
			// configure capManaged flag
			capManaged := parseLabelBool(labels, prefix, groupName, "capManaged", false)

			// configure netInterface
			netInterface := "eth0"
			labelValueAsString, exists = labels[prefix+groupName+".netInterface"]
			if exists {
				netInterface = labelValueAsString
			} else {
				debugLogger.Println("Using default netInterface of eth0 because " + prefix + groupName + ".netInterface was not set")
			}

			// configure pollRate
			pollRate := uint16(30)
			labelValueAsString, exists = labels[prefix+groupName+".pollRate"]
			if exists {
				val, err := strconv.Atoi(labelValueAsString)
				check(err)
				pollRate = uint16(val)
			} else {
				debugLogger.Println("Using default pollRate of 30 because " + prefix + groupName + ".pollRate was not set")
			}

			// configure sleepMethod
			sleepMethod := "stop"
			labelValueAsString, exists = labels[prefix+groupName+".sleepMethod"]
			if exists {
				sleepMethod = labelValueAsString
			} else {
				debugLogger.Println("Using default sleepMethod of stop because " + prefix + groupName + ".sleepMethod was not set")
			}

			groups[groupName] = LazyGroup{
				groupName:           groupName,
				inactiveTimeout:     inactiveTimeout,
				minPacketThreshold:  minPacketThreshold,
				ignoreActiveClients: ignoreActiveClients,
				disableInactivity:   disableInactivity,
				capManaged:          capManaged,
				netInterface:        netInterface,
				pollRate:            pollRate,
				ports:               ports,
				sleepMethod:         sleepMethod,
			}
		}
	}

	for _, g := range groups {
		debugLogger.Printf("%+v\n", g)
	}

	return groups
}

// general error handling
func check(err error) {
	if err != nil {
		// fmt.Println(err)
		panic(err)
	}
}
