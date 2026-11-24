// Slotted foot that holds a HUB75 panel upright on a desk.
// The panel's bottom edge drops into the slot: a low lip in front (so it
// hides as few pixels as possible) and a taller braced wall behind.
// All sizes in mm.
//
//   openscad -D panel=14.13 -o hardware/panel_stand_14.13.stl hardware/panel_stand.scad
//   openscad -D panel=14.6  -o hardware/panel_stand_14.6.stl  hardware/panel_stand.scad
//
// Print it lying on its side (the face without the number on the bed);
// no supports needed.

panel      = 14.13; // panel thickness, LED face to back of frame
clearance  = 0.4;   // added to the slot so the panel slides in
width      = 40;    // length of the stand along the panel's bottom edge

floor_h    = 3;     // base plate thickness
front_foot = 20;    // base in front of the panel
rear_foot  = 45;    // base behind the back wall
lip_t      = 3;     // front lip thickness
lip_h      = 4;     // front lip height above the slot floor
back_t     = 4;     // back wall thickness
back_h     = 25;    // back wall height above the slot floor

label      = true;  // engrave the panel thickness on one side

slot   = panel + clearance;
x_lip  = front_foot;
x_slot = x_lip + lip_t;
x_back = x_slot + slot;
x_brace = x_back + back_t;
depth  = x_brace + rear_foot;

module profile() {
    polygon([
        [0, 0], [depth, 0], [depth, floor_h],
        [x_brace, floor_h + back_h], [x_back, floor_h + back_h],
        [x_back, floor_h], [x_slot, floor_h],
        [x_slot, floor_h + lip_h], [x_lip, floor_h + lip_h],
        [x_lip, floor_h], [0, floor_h],
    ]);
}

// Built as a side profile, then stood upright: X = front to back, Z = up.
rotate([90, 0, 0])
    difference() {
        linear_extrude(width) profile();
        if (label)
            translate([x_brace + 2, floor_h + 1.5, width - 0.6])
                linear_extrude(1) text(str(panel), size = 5);
    }
