// Foot that holds a HUB75 panel upright on a desk by screwing into the back
// of the panel, so nothing in front covers any LEDs. The panel's bottom edge
// sits on the base; a plate behind it takes two screws into the pair of
// holes that runs along the panel's bottom edge, and a rib braces the plate
// to the base. Use two, one under each pair of holes. All sizes in mm.
//
//   openscad -o hardware/panel_screw_stand.stl hardware/panel_screw_stand.scad
//
// Print it standing on its base; no supports needed.

// Holes, the same pair the panel connectors use along a panel's edge.
along     = 63.5;  // hole centre to hole centre, along the bottom edge
hole_up   = 11.75; // hole centres above the panel's bottom edge
hole      = 4.5;   // hole diameter (4.5 = M4 clearance; screws measure 3.8)
head      = 9;     // counterbore for the screw head, on the back
grip      = 3;     // plate left under the screw head (3 = as thick as the
                   // connectors, so the same screws fit)
margin    = 6;     // hole centre to the plate's side edges

plate_t   = 5;     // plate thickness
plate_h   = 22;    // plate height above the panel's bottom edge
floor_h   = 3;     // base thickness
front_foot = 15;   // base in front of the LED face
rear_foot = 50;    // base behind the plate
rib_t     = 6;     // brace thickness

tilt      = 0;     // lean the panel back by this many degrees
panel     = 14.13; // panel thickness, LED face to back of frame; only used
                   // to place the front foot and, when tilted, the seat
seat      = 12;    // when tilted: how far under the panel the base rises to
                   // meet its bottom edge (less than the panel's thickness)

$fn = 96;

width = along + 2 * margin;

// A point given relative to the panel (v behind its back, u up from its
// bottom edge) placed in the side profile (x front to back, z up). The
// panel's bottom back corner sits at (x0, floor_h).
function at(v, u) = [x0 + v * cos(tilt) + u * sin(tilt),
                     floor_h - v * sin(tilt) + u * cos(tilt)];

x0     = front_foot + panel * cos(tilt);
x_back = at(plate_t, plate_t * tan(tilt))[0]; // plate's back face at the base
x_rear = x_back + rear_foot;

module profile() {
    a = at(-seat, 0);
    polygon(concat(
        [[0, 0], [0, floor_h]],
        tilt > 0 ? [[a[0], floor_h], a] : [],
        [at(0, 0), at(0, plate_h), at(plate_t, plate_h),
         [x_back, floor_h], [x_rear, floor_h], [x_rear, 0]]
    ));
}

module rib() {
    polygon([at(0, plate_h), at(plate_t, plate_h),
             [x_rear, floor_h], [x_rear, 0], [x0, 0]]);
}

// The plate's own frame: X behind the panel's back, Z up from its bottom edge.
module on_plate() {
    translate([x0, 0, floor_h]) rotate([0, tilt, 0]) children();
}

difference() {
    union() {
        rotate([90, 0, 0]) linear_extrude(width, center = true) profile();
        rotate([90, 0, 0]) linear_extrude(rib_t, center = true) rib();
    }

    on_plate()
        for (y = [-along / 2, along / 2]) {
            translate([-1, y, hole_up]) rotate([0, 90, 0])
                cylinder(d = hole, h = plate_t + 2);
            if (plate_t > grip)
                translate([grip, y, hole_up]) rotate([0, 90, 0])
                    cylinder(d = head, h = plate_t);
        }
}
